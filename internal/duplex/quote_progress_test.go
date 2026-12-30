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
	"github.com/chuanmingliu/golive/internal/tools"
)

const progressIntro = "按您确认的方案，"
const progressPrice = "总保费是11088.2元。"
const progressLines = "其中三者险300万是1530元，车损险70万是7560元，医保外用药三者共享保额是540元，交强险950元，车船税420元，其余的司机、乘客责任险和对应的医保外用药都是小额。"

func cutQuoteProgress(t *testing.T, request, heard, completed string) (*Engine, *quoteDelivery) {
	t.Helper()
	e, old := freeQuote(t)
	task := old.quoteDelivery.task
	task.Result.Output = []byte(`{"status":"quote","total":11088.2,"lines":[{"coverage":"三者险","choice":"300万","premium":1530},{"coverage":"车损险","choice":"70万","premium":7560},{"coverage":"医保外用药责任险-三者","choice":"共享保额","premium":540},{"coverage":"交强险","premium":950},{"coverage":"车船税","premium":420}]}`)
	cb := &Turn{ID: "new", QuoteResult: true, originRequest: request, streamingDraft: progressIntro + progressPrice + progressLines}
	e.startQuoteDelivery(task, cb)
	e.noteQuotePlayback(cb, PlaybackReport{SpokenText: heard, completedText: completed}, true)
	return e, cb.quoteDelivery
}

// Retry three times, each cut inside a different item. The estimated speech
// prefix can include the whole price even when its playback span never ended.
func TestQuoteCoverageRetryAcrossCuts(t *testing.T) {
	e, d := cutQuoteProgress(t, "按刚才确认的方案重新报个总价。", progressIntro+"总保费是1108", progressIntro)
	parts, price := d.remainingQuoteParts()
	if price != 0 || len(parts) != 7 || parts[0] != d.total.readout() || strings.Join(parts[1:], "") != progressLines {
		t.Fatalf("first retry price=%d parts=%q", price, parts)
	}
	all := parts
	for i, id := range []string{"retry1", "retry2", "retry3"} {
		owner := &Turn{ID: id, QuoteResult: true, Scripted: true, quoteDelivery: d, quoteDeliveryEpoch: d.epoch, Readout: strings.Join(parts, "")}
		d.total.owner = id
		n := 1
		if i == 0 {
			n = 2
		}
		played := strings.Join(parts[:n], "")
		e.noteQuotePlayback(owner, PlaybackReport{SpokenText: played + parts[n], completedText: played}, true)
		parts, price = d.remainingQuoteParts()
		if price != -1 || d.total.pending || d.total.heardBy != "retry1" || strings.Join(parts, "") != strings.Join(all[i+2:], "") {
			t.Fatalf("retry %d: price=%d parts=%q receipt=%+v", i, price, parts, d.total)
		}
	}
	e.noteQuotePlayback(&Turn{ID: "end", quoteDelivery: d, quoteDeliveryEpoch: d.epoch}, PlaybackReport{SpokenText: strings.Join(parts, "")}, false)
	if d.status != "complete" || d.coverageRemaining() != 0 || d.total.pending {
		t.Fatalf("unfinished: %+v", d)
	}
}

func TestQuoteCoverageRetryOrdering(t *testing.T) {
	for _, tc := range []struct {
		name, request, heard, completed string
		price                           int
	}{
		{"coverage-first", "先讲保障范围，再告诉我总价。", progressIntro + "总保费是1108", progressIntro, 6},
		{"intro", "请报价。", progressIntro, progressIntro, 6},
		{"partial-decimal", "请报价。", progressIntro + "总保费是11088.", progressIntro, 0},
		{"played-price", "请报价。", progressIntro + progressPrice + "其中三", progressIntro + progressPrice, -1},
		{"first-line-played", "请报价。", progressIntro + progressPrice + "其中三者险300万是1530元，车损险70万是75", progressIntro + progressPrice + "其中三者险300万是1530元，", -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, d := cutQuoteProgress(t, tc.request, tc.heard, tc.completed)
			parts, price := d.remainingQuoteParts()
			if price != tc.price || (price >= 0 && parts[price] != d.total.readout()) {
				t.Fatalf("price=%d parts=%q", price, parts)
			}
			if tc.name == "first-line-played" && (len(parts) != 5 || !strings.HasPrefix(parts[0], "车损险70万是7560元")) {
				t.Fatalf("completed first line replayed: %q", parts)
			}
		})
	}
}

type quoteProgressFixture struct{ calls, quotes atomic.Int32 }

func (f *quoteProgressFixture) Execute(context.Context, tools.Tool, tools.Request) tools.Result {
	f.quotes.Add(1)
	return tools.Result{Output: []byte(`{"status":"quote","total":4543,"lines":[{"coverage":"玻璃险","choice":"2万","premium":230.8},{"coverage":"划痕险","choice":"5000元","premium":860},{"coverage":"车损险","premium":3452.2}]}`)}
}

func (*quoteProgressFixture) Name() string { return "quote-progress" }
func (l *quoteProgressFixture) Stream(_ context.Context, _ provider.LLMRequest) (<-chan provider.LLMDelta, error) {
	out := make(chan provider.LLMDelta, 1)
	defer close(out)
	switch l.calls.Add(1) {
	case 1:
		out <- provider.LLMDelta{ToolCall: &provider.ToolCall{ID: "price", Name: "quote_total", Arguments: "{}"}}
	case 2:
		out <- provider.LLMDelta{Text: "按您确认的方案，总保费是4543元。其中玻璃险保额两万是230.8元，划痕险保额五千是860元，其他险种另有说明。"}
	case 3:
		out <- provider.LLMDelta{Text: "保额指赔付的上限。"}
	default:
		out <- provider.LLMDelta{Text: "定损就是核定损失金额。"}
	}
	return out, nil
}

// Use the actual player to verify that a sentence split into fixed inputs
// gives a receipt for each finished premium, even if the next one is cut.
func TestQuoteCoverageRetryPaced(t *testing.T) {
	opts := quoteConfig()
	cfg := &opts.Cfg.Duplex
	cfg.QuoteInterruptionRecovery = true
	cfg.Opener = false
	cfg.PhraseCache = false
	cfg.PlaybackPaced = true
	cfg.PlaybackLeadMS = 40
	tts := mock.NewTTS()
	tts.MSPerRune = 50
	// Supply each short synthesis as one block. The real player still
	// paces its frames, but a partial span now has a stable duration.
	tts.ChunkMS = int(64 * tts.MSPerRune)
	c := newCollector(opts.Cfg.ClientRate)
	llm := &quoteProgressFixture{}

	e := startQuoteEngine(t, opts, Deps{ASR: mock.NewASR("合成输入"), LLM: llm, TTS: tts, Emit: c.emit}, llm)
	submit := func(s string) {
		e.SubmitItem(live.ResponseItem{Type: "message", Role: "user", Content: live.TextContent("input_text", s)}, "")
		e.ContinueResponse("")
	}
	hear := func(s string) {
		t.Helper()
		waitFor(t, s, 6*time.Second, func() bool { _, heard := e.player.Heard(); return strings.Contains(heard, s) })
	}
	// Observe and cut on the engine loop. A cumulative prefix can also
	// contain a line that already finished, so check both boundaries on
	// the current quote owner before submitting the next follow-up.
	cutAfter := func(prefix, end, reply string) {
		t.Helper()
		waitFor(t, prefix, 6*time.Second, func() bool {
			interrupted := make(chan bool, 1)
			e.post(func() {
				id, heard := e.player.Heard()
				d := e.tools.quoteDelivery
				if d == nil || id == "" || id != d.total.owner || !strings.Contains(heard, prefix) || strings.Contains(heard, end) {
					interrupted <- false
					return
				}
				e.interrupt()
				interrupted <- true
			})
			return <-interrupted
		})
		probeBarrier(e)
		submit(reply)
	}
	submit("按刚才的方案重新报价。")
	cutAfter("总保费是45", "总保费是4543元", "保额是什么意思？")
	hear("赔付的上限")
	hear("这份方案的总保费是4543元")
	cutAfter("划痕险保额", "划痕险保额五千是860元", "定损是什么意思？")
	hear("核定损失")
	hear("划痕险保额")
	heard := make(chan string, 1)
	e.post(func() { heard <- e.tracker.Current().Readout })
	if got := <-heard; !strings.HasPrefix(got, "划痕险保额") || strings.Contains(got, "玻璃险") || strings.Contains(got, "4543元") {
		t.Fatalf("replayed price or first premium: %q", got)
	}
	waitFor(t, "last line receipt", 3*time.Second, func() bool {
		done := make(chan bool, 1)
		e.post(func() {
			d := e.tools.quoteDelivery
			done <- d.status == "complete" && !d.total.pending && d.coverageRemaining() == 0
		})
		return <-done
	})
	if llm.quotes.Load() != 1 || llm.calls.Load() != 4 {
		t.Fatalf("unexpected model=%d pricing=%d", llm.calls.Load(), llm.quotes.Load())
	}
}

func TestQuoteCoverageRetryInterruptedAgainDuringTotal(t *testing.T) {
	e, d := cutQuoteProgress(t, "请报价。", "一共一万一千", "")
	parts, price := d.remainingQuoteParts()
	if price != 0 {
		t.Fatalf("price not first: %q", parts)
	}
	retry := &Turn{ID: "retry", Scripted: true, QuoteResult: true, quoteDelivery: d, quoteDeliveryEpoch: d.epoch, Readout: strings.Join(parts, "")}
	d.total.owner = retry.ID
	e.noteQuotePlayback(retry, PlaybackReport{SpokenText: parts[0]}, true)
	next, index := d.remainingQuoteParts()
	if index != 0 || strings.Join(next, "") != retry.Readout || !d.total.pending {
		t.Fatalf("lost total or coverage: %q", next)
	}
}

func TestQuoteCoverageRetryMatchingLineIsNotTotal(t *testing.T) {
	e, cb := freeQuote(t)
	d := cb.quoteDelivery
	cb.streamingDraft = "玻璃险保额两万是4543元。总价4543元。"
	e.noteQuotePlayback(cb, PlaybackReport{}, true)
	parts, price := d.remainingQuoteParts()
	if price != 1 {
		t.Fatalf("expected premium before price: %q", parts)
	}
	retry := &Turn{ID: "retry", Scripted: true, QuoteResult: true, quoteDelivery: d, quoteDeliveryEpoch: d.epoch, Readout: strings.Join(parts, "")}
	d.total.owner = retry.ID
	e.noteQuotePlayback(retry, PlaybackReport{SpokenText: parts[0] + "这份", completedText: parts[0]}, true)
	if !d.total.pending || d.coverageRemaining() != 0 {
		t.Fatalf("a line retired the total: %+v", d)
	}
}
