package duplex

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/chuanmingliu/golive/internal/provider/mock"
)

func freeQuote(t *testing.T) (*Engine, *Turn) {
	t.Helper()
	e, original := recoveryEngine(t)
	first := &Turn{ID: "first", QuoteResult: true}
	e.startQuoteDelivery(original.quoteDelivery.task, first)
	return e, first
}

func TestQuoteTotalOnlyPlayedSpansCount(t *testing.T) {
	e, first := freeQuote(t)
	d := first.quoteDelivery
	if d.total.amount != "4543" {
		t.Fatal(d.total)
	}
	e.noteQuotePlayback(first, PlaybackReport{SpokenText: "合计4543元。"}, false)
	if d.status != "complete" || d.total.pending {
		t.Fatal(d)
	}
	// A late cut supersedes an optimistic natural completion. Even a complete
	// looking estimated prefix is insufficient if its audio was still in flight.
	e.noteQuotePlayback(first, PlaybackReport{SpokenText: "合计4543元", completedText: "合计"}, true)
	if !d.total.pending || d.status != "interrupted" {
		t.Fatal(d)
	}
	q := &Turn{ID: "question"}
	e.quoteRecoveryPrompt(q)
	e.noteQuotePlayback(q, PlaybackReport{SpokenText: "这是赔偿的上限。"}, false)
	if !d.total.pending {
		t.Fatal("unrelated answer discarded the price")
	}
	e.noteQuotePlayback(q, PlaybackReport{SpokenText: "总价4543元。"}, false)
	e.noteQuotePlayback(first, PlaybackReport{}, true)
	if d.total.pending || d.status != "complete" {
		t.Fatal("old cut reopened a heard total")
	}
}

func TestQuoteTotalDoesNotRestartAfterPrice(t *testing.T) {
	e, first := freeQuote(t)
	e.noteQuotePlayback(first, PlaybackReport{SpokenText: "合计4543元。另外", completedText: "合计4543元。"}, true)
	other := &Turn{ID: "other"}
	e.quoteRecoveryPrompt(other)
	e.noteQuotePlayback(other, PlaybackReport{}, true)
	if d := first.quoteDelivery; d.status != "complete" || d.total.pending {
		t.Fatal(d)
	}
}

func TestQuoteTotalHonorsControlsAndReplacement(t *testing.T) {
	for _, action := range []string{"pause", "cancel"} {
		t.Run(action, func(t *testing.T) {
			e, first := freeQuote(t)
			d := first.quoteDelivery
			e.noteQuotePlayback(first, PlaybackReport{}, true)
			control := &Turn{ID: "control"}
			e.applyQuoteDeliveryCall(provider.ToolCall{Arguments: `{"task_id":"quote-1","action":"` + action + `"}`}, control)
			e.noteQuotePlayback(first, PlaybackReport{SpokenText: "总价4543元。"}, false)
			if d.status != "paused" && d.status != "cancelled" {
				t.Fatal(d)
			}
			e.maybeResumeQuoteTotal()
			e.startQuoteDelivery(d.task, &Turn{ID: "replacement", QuoteResult: true})
			if d.status != "superseded" || e.tools.quoteDelivery.total.owner != "replacement" {
				t.Fatal("stale amount pending")
			}
		})
	}
}

type cutPriceDialogue struct{ n atomic.Int32 }

func (*cutPriceDialogue) Name() string { return "cut-price" }
func (l *cutPriceDialogue) Stream(ctx context.Context, req provider.LLMRequest) (<-chan provider.LLMDelta, error) {
	out := make(chan provider.LLMDelta, 1)
	defer close(out)
	if l.n.Add(1) == 1 {
		out <- provider.LLMDelta{ToolCall: &provider.ToolCall{ID: "initial-quote", Name: "quote_total", Arguments: `{}`}}
		return out, nil
	}
	text := "这份方案已经算好了，全部加起来是4543元。"
	for _, m := range req.Messages {
		if m.Role == provider.RoleUser && strings.Contains(m.Content, "保额") {
			text = "保额就是赔付的上限。"
		}
		if m.Role == provider.RoleUser && strings.Contains(m.Content, "免赔额") {
			text = "免赔额是您自己承担的部分。"
		}
	}
	out <- provider.LLMDelta{Text: text}
	return out, nil
}

// Exercise the real asynchronous tool, paced player, and two consecutive
// barge-ins. The follow-ups deliberately omit the price from model output.
func TestQuoteTotalPacedRecovery(t *testing.T) {
	opts := quoteConfig()
	cfg := &opts.Cfg.Duplex
	cfg.QuoteInterruptionRecovery = true
	cfg.Opener = false
	cfg.PhraseCache = false
	cfg.PlaybackPaced = true
	cfg.PlaybackLeadMS = 40
	c := newCollector(opts.Cfg.ClientRate)
	tts := mock.NewTTS()
	tts.MSPerRune = 60
	exec := &recoveryQuoteExecutor{}
	llm := &cutPriceDialogue{}
	e := startQuoteEngine(t, opts, Deps{ASR: mock.NewASR("合成输入"), LLM: llm, TTS: tts, Emit: c.emit}, exec)
	submit := func(text string) {
		e.SubmitItem(live.ResponseItem{Type: "message", Role: "user", Content: live.TextContent("input_text", text)}, "")
		e.ContinueResponse("")
	}
	hear := func(phrase string) {
		t.Helper()
		waitFor(t, phrase, 7*time.Second, func() bool { _, heard := e.player.Heard(); return strings.Contains(heard, phrase) })
	}
	cut := func(text string) { e.post(func() { e.interrupt() }); probeBarrier(e); submit(text) }
	submit("帮我算一下总价。")
	hear("这份方案已经")
	cut("保额是什么意思？")
	hear("赔付的上限")
	hear("这份方案的总")
	cut("免赔额是什么意思？")
	hear("免赔额就是理赔时")
	hear("自己承担的损失金额")
	hear("4543元")
	waitFor(t, "complete price receipt", 3*time.Second, func() bool {
		ready := make(chan bool, 1)
		e.post(func() {
			d := e.tools.quoteDelivery
			ready <- d != nil && d.status == "complete" && !d.total.pending && d.total.heardBy == d.total.owner
		})
		return <-ready
	})
	// The deductible question uses the local definition and no fourth completion.
	if exec.calls.Load() != 1 || llm.n.Load() != 3 {
		t.Fatalf("unexpected retries: tool=%d model=%d", exec.calls.Load(), llm.n.Load())
	}
}

func TestQuoteTotalPreAudioCutAndUninterruptedAnswer(t *testing.T) {
	e, first := freeQuote(t)
	if !first.quoteDelivery.total.pending {
		t.Fatal("lost callback before first frame")
	}
	e.noteQuotePlayback(first, PlaybackReport{SpokenText: "本次只讲明细。"}, false)
	if first.quoteDelivery.total.pending {
		t.Fatal("uninterrupted answer unexpectedly armed a retry")
	}
}
