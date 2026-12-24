package duplex

import (
	"context"
	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/chuanmingliu/golive/internal/provider/mock"
	"strings"
	"testing"
	"time"
)

type coverageFixture struct {
	calls  int
	inline bool
}

func (*coverageFixture) Name() string { return "coverage-fixture" }
func (l *coverageFixture) Stream(_ context.Context, req provider.LLMRequest) (<-chan provider.LLMDelta, error) {
	out := make(chan provider.LLMDelta, 1)
	defer close(out)
	l.calls++
	switch l.calls {
	case 1:
		out <- provider.LLMDelta{ToolCall: &provider.ToolCall{ID: "first-quote", Name: "quote_total", Arguments: "{}"}}
	case 2:
		out <- provider.LLMDelta{Text: "算好了。三者险保的是您对第三方造成的损失。总保费是4543元。"}
	case 3:
		reply := "保额就是保险公司最多能赔多少。"
		if l.inline {
			reply += "这次总价是4543元。"
		}
		out <- provider.LLMDelta{Text: reply}
	default:
		out <- provider.LLMDelta{Text: "免赔额是需要您自己承担的部分。"}
	}
	return out, nil
}

func TestQuoteInterruptedCoveragePaced(t *testing.T) {
	for _, inline := range []bool{false, true} {
		name := "separate"
		if inline {
			name = "inline"
		}
		t.Run(name, func(t *testing.T) {
			opts := quoteConfig()
			cfg := &opts.Cfg.Duplex
			cfg.QuoteInterruptionRecovery = true
			cfg.Opener = false
			cfg.PhraseCache = false
			cfg.PlaybackPaced = true
			cfg.PlaybackLeadMS = 40
			tts := mock.NewTTS()
			tts.MSPerRune = 55
			exec := &recoveryQuoteExecutor{}
			llm := &coverageFixture{inline: inline}
			c := newCollector(opts.Cfg.ClientRate)
			e := startQuoteEngine(t, opts, Deps{ASR: mock.NewASR("合成输入"), LLM: llm, TTS: tts, Emit: c.emit}, exec)
			submit := func(text string) {
				e.SubmitItem(live.ResponseItem{Type: "message", Role: "user", Content: live.TextContent("input_text", text)}, "")
				e.ContinueResponse("")
			}
			hear := func(phrase string) {
				t.Helper()
				waitFor(t, phrase, 5*time.Second, func() bool { _, heard := e.player.Heard(); return strings.Contains(heard, phrase) })
			}
			cut := func(text string) { e.post(func() { e.interrupt() }); probeBarrier(e); submit(text) }
			submit("先讲保障范围，再告诉我总价。")
			hear("三者险保")
			cut("保额是什么意思？")
			hear("最多能赔")
			if inline {
				hear("4543元")
			}
			hear("三者险保")
			cut("免赔额是什么意思？")
			hear("自己承担")
			hear("第三方造成的损失")
			if !inline {
				hear("4543元")
			}
			waitFor(t, "both parts played", 3*time.Second, func() bool {
				done := make(chan bool, 1)
				e.post(func() {
					d := e.tools.quoteDelivery
					done <- d.status == "complete" && d.total.heardBy != "" && !d.total.pending && (d.total.heardBy == d.total.owner) != inline
				})
				return <-done
			})
			if exec.calls.Load() != 1 {
				t.Fatal("reissued pricing task")
			}
		})
	}
}

// Playback proof belongs to an individual clause, even when another turn
// supplies the price first. A late cut can only revoke its own receipt.
func TestQuoteCoverageReceipts(t *testing.T) {
	e, cb := freeQuote(t)
	d := cb.quoteDelivery
	cb.streamingDraft = "算好了。玻璃险保障玻璃破损；划痕险赔偿漆面划伤；总价是4543元。"
	e.noteQuotePlayback(cb, PlaybackReport{SpokenText: "算好了。玻璃险保障玻璃破损；划痕险赔偿漆面", completedText: "算好了。玻璃险保障玻璃破损；"}, true)
	if got := strings.Join(d.unheardCoverage(), ""); got != "划痕险赔偿漆面划伤。" || !d.total.pending {
		t.Fatalf("unexpected tail %q", got)
	}
	inline := &Turn{ID: "answer"}
	e.quoteRecoveryPrompt(inline)
	e.noteQuotePlayback(inline, PlaybackReport{SpokenText: "总价是4543元。"}, false)
	if d.status != "interrupted" || d.coverageRemaining() != 1 || d.total.pending {
		t.Fatal("inline price discarded outstanding coverage")
	}
	retry := &Turn{ID: "resume"}
	e.quoteRecoveryPrompt(retry)
	d.total.owner = retry.ID
	e.noteQuotePlayback(retry, PlaybackReport{SpokenText: "划痕险赔偿漆面划伤。"}, false)
	if d.status != "complete" || d.coverageRemaining() != 0 {
		t.Fatal("missing coverage receipt")
	}
	e.noteQuotePlayback(retry, PlaybackReport{SpokenText: "划痕险赔偿漆面划伤。"}, true)
	if d.coverageRemaining() != 1 || d.total.pending {
		t.Fatal("late cut restarted the price or lost the clause")
	}
}

func TestQuoteCoverageWhenTotalAlreadyPlayed(t *testing.T) {
	e, cb := freeQuote(t)
	d := cb.quoteDelivery
	cb.AppendResponse("合计4543元。划痕险保障漆面损伤。")
	e.noteQuotePlayback(cb, PlaybackReport{completedText: "合计4543元。"}, true)
	if d.coverageRemaining() != 1 || d.total.pending {
		t.Fatal("cut after price did not preserve just the explanation")
	}
	q := &Turn{ID: "q"}
	e.quoteRecoveryPrompt(q)
	e.noteQuotePlayback(q, PlaybackReport{SpokenText: "划痕险保障漆面损伤。"}, false)
	if d.status != "complete" || d.coverageRemaining() != 0 || d.total.pending {
		t.Fatal("follow-up already supplied the entire answer")
	}
}

func TestQuoteCoverageNoUnsolicitedReadout(t *testing.T) {
	for _, draft := range []string{"算好了。您看要不要加微信？", "算好了。三者险三百万的方案，合计4543元。", "保费一共是4543元。", "这个价格里含了三者险的保费。"} {
		e, cb := freeQuote(t)
		cb.AppendResponse(draft)
		e.noteQuotePlayback(cb, PlaybackReport{}, true)
		if n := cb.quoteDelivery.coverageRemaining(); n != 0 {
			t.Errorf("%q armed %d unrelated coverage points", draft, n)
		}
	}
}

func TestQuoteCoverageSelectedLinesForEarlyCut(t *testing.T) {
	e, old := freeQuote(t)
	task := old.quoteDelivery.task
	task.Result.Output = []byte(`{"status":"quote","total":4543,"lines":[{"coverage":"玻璃险","choice":"国产"},{"coverage":"划痕险","choice":"2000元"}]}`)
	e.history = []provider.Message{{Role: provider.RoleUser, Content: "算完先讲讲保障范围，再说价格。"}}
	cb := &Turn{ID: "cb", QuoteResult: true, originRequest: "帮我算个总价。"}
	e.startQuoteDelivery(task, cb)
	d := cb.quoteDelivery
	if d.coverageRemaining() == 0 {
		t.Fatal("pre-audio cut would lose split coverage request")
	}
	cb.streamingDraft = "算好了。玻璃险保障的是"
	e.noteQuotePlayback(cb, PlaybackReport{completedText: "算好了。"}, true)
	tail := strings.Join(d.unheardCoverage(), "")
	if !strings.Contains(tail, "玻璃险") || !strings.Contains(tail, "划痕险") || strings.Contains(tail, "保障的是") {
		t.Fatalf("bad fallback %q", tail)
	}
}

func TestQuoteCoverageExplicitPriceOnlyFollowup(t *testing.T) {
	e, cb := freeQuote(t)
	cb.AppendResponse("玻璃险保障玻璃破损。合计4543元。")
	e.noteQuotePlayback(cb, PlaybackReport{}, true)
	d := cb.quoteDelivery
	if d.coverageRemaining() != 1 {
		t.Fatal("no interrupted coverage")
	}
	q := &Turn{ID: "q", Transcript: "只说总价。"}
	e.quoteRecoveryPrompt(q)
	e.noteQuotePlayback(q, PlaybackReport{SpokenText: "一共4543元。"}, false)
	if d.coverageRemaining() != 0 || d.total.pending || d.status != "complete" {
		t.Fatal("ignored narrower request")
	}
}

func TestQuoteCoverageIncompleteListKeepsOnlyUnheardSelections(t *testing.T) {
	e, first := freeQuote(t)
	d := first.quoteDelivery
	d.coverageRequested = true
	d.task.Result.Output = []byte(`{"status":"quote","total":4543,"lines":[{"coverage":"划痕险","choice":"2000元"},{"coverage":"车损险","choice":"投保"},{"coverage":"玻璃险","choice":"不投保"}]}`)
	first.streamingDraft = "划痕险保障车漆划伤；玻璃险保障车窗，保费999元。车损险负责自"
	e.noteQuotePlayback(first, PlaybackReport{completedText: "划痕险保障车漆划伤；"}, true)
	if got := strings.Join(d.unheardCoverage(), ""); got != "这份方案包括车损险。" {
		t.Fatalf("missing or unquoted coverage in %q", got)
	}
}

func TestQuoteCoverageLatestScopeWins(t *testing.T) {
	e, old := freeQuote(t)
	e.history = []provider.Message{{Role: provider.RoleUser, Content: "还是只报总价吧。"}}
	cb := &Turn{ID: "cb", QuoteResult: true, originRequest: "先讲讲保障范围。"}
	e.startQuoteDelivery(old.quoteDelivery.task, cb)
	cb.AppendResponse("划痕险保障车漆划伤。总价是4543元。")
	e.noteQuotePlayback(cb, PlaybackReport{}, true)
	if d := cb.quoteDelivery; !d.total.pending || d.coverageRemaining() != 0 {
		t.Fatal("ignored latest price-only request")
	}
}

// A conversational answer can also supply several items with prices in
// between. Keep the rest without re-reading the entire original list.
func TestQuoteCoveragePartialInlineList(t *testing.T) {
	e, cb := freeQuote(t)
	d := cb.quoteDelivery
	d.coverageRequested = true
	d.task.Result.Output = []byte(`{"status":"quote","total":4543,"lines":[{"coverage":"三者险","choice":"300万"},{"coverage":"车损险","choice":"70万"},{"coverage":"司机责任险","choice":"2万"},{"coverage":"乘客责任险","choice":"2万"},{"coverage":"交强险","choice":"投保"},{"coverage":"车船税","choice":"是"}]}`)
	cb.streamingDraft = "算好了。这次方案是三者险300万、车损险70万、司机责任险2万、乘客责任险2万，交强险和车船税也都包含在内。"
	e.noteQuotePlayback(cb, PlaybackReport{completedText: "算好了。"}, true)
	q := &Turn{ID: "q", Transcript: "免赔额是什么意思？"}
	note := e.quoteRecoveryPrompt(q)
	if strings.Contains(note, "自然接回") || !strings.Contains(note, "quote_delivery") {
		t.Error("conflicting resume instructions or missing controls")
	}
	e.noteQuotePlayback(q, PlaybackReport{SpokenText: "免赔额是自付部分。车损险70万保费3000元，司机责任险2万保费16元，乘客责任险2万保费64元，交强险950元，车船税420元，总价4543元。"}, false)
	if got := strings.Join(d.unheardCoverage(), ""); got != "这份方案包括三者险300万。" || d.total.pending {
		t.Fatalf("replaying inline answer: %q pending=%v", got, d.total.pending)
	}
}

func TestQuoteCoverageBareNameDoesNotRetireLimitOrExplanation(t *testing.T) {
	e, cb := freeQuote(t)
	d := cb.quoteDelivery
	d.coverageRequested = true
	cb.streamingDraft = "划痕险保障车漆划伤；玻璃险保障玻璃破损。"
	e.noteQuotePlayback(cb, PlaybackReport{}, true)
	q := &Turn{ID: "q", Transcript: "多少钱？"}
	e.quoteRecoveryPrompt(q)
	e.noteQuotePlayback(q, PlaybackReport{SpokenText: "划痕险100元，玻璃险200元，总价4543元。"}, false)
	if d.coverageRemaining() != 2 {
		t.Fatalf("lost explanations: %+v", d.coverage)
	}
}

func TestQuoteCoverageInlineListLateCut(t *testing.T) {
	e, cb := freeQuote(t)
	d := cb.quoteDelivery
	d.coverageRequested = true
	cb.streamingDraft = "这份方案包括车损险70万、乘客责任险2万。"
	e.noteQuotePlayback(cb, PlaybackReport{}, true)
	q := &Turn{ID: "q", Transcript: "具体保额呢？"}
	e.quoteRecoveryPrompt(q)
	e.noteQuotePlayback(q, PlaybackReport{SpokenText: "车损险70万，乘客责任险2万。"}, false)
	if d.coverageRemaining() != 0 {
		t.Fatal("missed a complete list")
	}
	e.noteQuotePlayback(q, PlaybackReport{completedText: "车损险70万。"}, true)
	if got := strings.Join(d.unheardCoverage(), ""); got != "这份方案包括乘客责任险2万。" {
		t.Fatalf("late cut: %q", got)
	}
	for _, reply := range []string{"不是车损险70万。", "车损险7万。", "车损险保费2000元。", "如果车损险70万呢？"} {
		if _, ok := remainingList(cb.streamingDraft, reply); ok {
			t.Errorf("retired selection for %q", reply)
		}
	}
}
