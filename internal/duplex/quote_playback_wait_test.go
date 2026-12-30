package duplex

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/chuanmingliu/golive/internal/provider/mock"
	"github.com/chuanmingliu/golive/internal/tools"
)

func TestQuoteRepeatApprovalAndBareWait(t *testing.T) {
	for _, text := range []string{"就按这个重新报价吧。", "按这份方案再报个价。", "等您报价。", "等你报两个价格。", "我等您。"} {
		t.Run(text, func(t *testing.T) {
			e, task, _ := confirmedComparison(t)
			e.userOpen = true
			turn := e.tracker.Begin(text, false)
			e.commitTurn(turn)
			if reply := e.directQuoteReply(turn); reply == "" || !turn.ackOnly || strings.ContainsAny(reply, "元0123456789") {
				t.Fatalf("generated unsafe wait: %q", reply)
			}
			call := revisionCall(string(task.Request.Arguments))
			_, id, coalesced := e.submitTask(backendJob{turn: turn}, call, task.Tool)
			if id != "" || coalesced == nil || coalesced.task != task || task.Cancelled() || e.tools.quoteRevisionSerial != 1 {
				t.Fatal("started another calculation")
			}
			e.onTaskDone(task)
			e.userOpen = false
			if !e.handleExplicitQuote(text) || e.tools.delivered != 1 || e.tools.lastResult != task || len(e.tools.deliveries) > 0 || !e.tracker.Current().QuoteResult {
				t.Fatal("missed the ready price")
			}
		})
	}
}

func TestQuoteWaitDuringPlaybackGuards(t *testing.T) {
	e, cb := freeQuote(t)
	d := cb.quoteDelivery
	e.tools.byName = map[string]tools.Tool{"quote_total": d.task.Tool}
	turn := &Turn{Transcript: "我等您。", interruption: &live.InterruptionContext{ItemID: cb.ID, Request: "就按这个重新报价吧。"}}
	if got := e.directQuoteReply(turn); got != "好。" || !turn.ackOnly {
		t.Fatalf("lost wait before truncation receipt: %q", got)
	}
	e.noteQuotePlayback(cb, PlaybackReport{}, true)
	for _, text := range []string{"等一下。", "等您报价，免赔额是什么意思？", "我等您，改成三百万。", "先别报了。", "我不等了。", "我等您，把车损去掉。", "换个方案重新报价吧。"} {
		test := &Turn{Transcript: text}
		if e.waitingDuringQuote(test) || e.waitingQuoteID(test) != "" {
			t.Errorf("lost mixed request: %s", text)
		}
	}
	turn.interruption.ItemID = "another-question"
	if e.waitingDuringQuote(turn) {
		t.Fatal("consumed independent explanation")
	}
	turn.interruption = nil
	for _, status := range []string{"paused", "complete", "cancelled", "superseded"} {
		d.status = status
		if e.waitingDuringQuote(turn) {
			t.Fatalf("reopened %s quote", status)
		}
	}
}

type waitPlaybackFixture struct{ calls, model atomic.Int32 }

func (*waitPlaybackFixture) Name() string { return "quote-playback-wait" }
func (f *waitPlaybackFixture) Execute(context.Context, tools.Tool, tools.Request) tools.Result {
	f.calls.Add(1)
	return tools.Result{Output: json.RawMessage(`{"status":"quote","currency":"CNY","total":11088.2,"selection":{"三者险":"400万"},"lines":[{"coverage":"三者险","choice":"400万","premium":1380}]}`)}
}
func (f *waitPlaybackFixture) Stream(context.Context, provider.LLMRequest) (<-chan provider.LLMDelta, error) {
	out := make(chan provider.LLMDelta, 1)
	defer close(out)
	switch f.model.Add(1) {
	case 1:
		out <- provider.LLMDelta{ToolCall: &provider.ToolCall{ID: "quote", Name: "quote_total", Arguments: "{}"}}
	case 2:
		out <- provider.LLMDelta{Text: "算好了。三者险保的是您对第三方造成的损失。总保费是11088.2元。"}
	default:
		out <- provider.LLMDelta{Text: "总价一共11088块2。"}
	}
	return out, nil
}

// Cut the live callback while its coverage is playing, before its total.
// Only the deterministic remaining clauses may supply that price.
func TestQuoteWaitPacedPlayback(t *testing.T) {
	testQuotePlaybackRequest(t, "我等您。", false)
}

func testQuotePlaybackRequest(t *testing.T, request string, inline bool) {
	t.Helper()
	opts := quoteConfig()
	cfg := &opts.Cfg.Duplex
	cfg.QuoteInterruptionRecovery = true
	cfg.InterruptionRecovery = true
	cfg.Opener = false
	cfg.PhraseCache = false
	cfg.PlaybackPaced = true
	cfg.PlaybackLeadMS = 40
	tts := mock.NewTTS()
	tts.MSPerRune = 45
	f := &waitPlaybackFixture{}
	c := newCollector(opts.Cfg.ClientRate)
	e := startQuoteEngine(t, opts, Deps{ASR: mock.NewASR(""), LLM: f, TTS: tts, Emit: c.emit}, f)
	submit := func(text string) {
		e.SubmitItem(live.ResponseItem{Type: "message", Role: "user", Content: live.TextContent("input_text", text)}, "")
		e.ContinueResponse("")
	}
	hear := func(phrase string) {
		t.Helper()
		waitFor(t, phrase, 5*time.Second, func() bool { _, heard := e.player.Heard(); return strings.Contains(heard, phrase) })
	}
	submit("先讲保障范围，再告诉我总价。")
	hear("三者险保")
	e.post(func() { e.interrupt() })
	probeBarrier(e)
	submit(request)
	hear("第三方造成的损失")
	hear("11088.2元")
	waitFor(t, "completed callback", 3*time.Second, func() bool {
		done := make(chan bool, 1)
		e.post(func() {
			d := e.tools.quoteDelivery
			complete := d != nil && d.status == "complete" && d.coverageRemaining() == 0 && !d.total.pending
			if inline {
				done <- complete && d.total.heardBy != "" && d.total.heardBy != d.initialTurn && d.total.owner == d.initialTurn
			} else {
				done <- complete && d.total.heardBy == d.total.owner && d.total.owner != d.initialTurn
			}
		})
		return <-done
	})
	if f.calls.Load() != 1 || f.model.Load() != 2 || strings.Contains(c.allOutput(), "块2") {
		t.Fatalf("calls %d, model %d, output %q", f.calls.Load(), f.model.Load(), c.allOutput())
	}
}
