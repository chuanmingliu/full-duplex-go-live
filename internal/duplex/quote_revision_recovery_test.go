package duplex

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/chuanmingliu/golive/internal/config"
	"github.com/chuanmingliu/golive/internal/tools"
)

// The first readout is structured. Its replacement is normally free-form.
// The user never asks for the details twice.
func interruptedPlan(t *testing.T) (*Engine, *Turn) {
	t.Helper()
	e := confirmationEngine()
	e.opts.Cfg = config.Default()
	e.opts.Cfg.Duplex.QuoteInterruptionRecovery = true
	snap, v := e.memorySnapshot()
	old := e.tools.lastResult
	old.ID = "base"
	old.Request = tools.Request{Memory: snap, MemoryVersion: v}
	old.Result.Output = []byte(`{"status":"quote","total":3600,"selection":{"三者险":"200万","车损险":true},"lines":[{"coverage":"三者险","choice":"200万","premium":1100},{"coverage":"车损险","choice":"55万","premium":2500}]}`)
	initial := &Turn{ID: "base-readout", QuoteResult: true, Readout: "一共3600元。其中三者险200万保费1100元，车损险55万保费2500元。"}
	e.startQuoteDelivery(old, initial)
	e.noteQuotePlayback(initial, PlaybackReport{SpokenText: "一共3600元。其中三者险200万", completedText: "一共3600元。"}, true)
	return e, initial
}

func TestQuoteRevisedBreakdownSurvivesCut(t *testing.T) {
	e, first := interruptedPlan(t)
	edit := &Turn{ID: "edit", Transcript: "三者改四百万。"}
	_, reply := e.prepareQuoteRevision(edit, revisionCall(`{"config":{"三者险":"400万"}}`))
	if e.tools.quoteRevision == nil {
		t.Fatal(reply)
	}
	confirm := &Turn{ID: "confirm", Transcript: "其他都不变，就按这个报多少钱？"}
	pending := e.tools.quoteRevision
	revised, reply := e.prepareQuoteRevision(confirm, revisionCall(confirmationArgs(pending.ID, "confirm")))
	if reply != "" {
		t.Fatal(reply)
	}
	if err := e.applyQuoteRevision(revised); err != nil {
		t.Fatal(err)
	}
	snap, v := e.memorySnapshot()
	next := &tools.Task{ID: "revised", Tool: first.quoteDelivery.task.Tool, Request: tools.Request{Arguments: json.RawMessage(revised.Arguments), Memory: snap, MemoryVersion: v}, Result: tools.Result{Output: []byte(`{"status":"quote","total":3950,"selection":{"三者险":"400万","车损险":true},"lines":[{"coverage":"三者险","choice":"400万","premium":1440},{"coverage":"车损险","choice":"55万","premium":2510}]}`)}}
	e.tools.bindRevisedBreakdown(pending, next.ID, confirm)
	cb := &Turn{ID: "callback", QuoteResult: true, originRequest: confirm.Transcript}
	e.startQuoteDelivery(next, cb)
	d := cb.quoteDelivery
	cb.streamingDraft = "这次的报价算好了。"
	e.noteQuotePlayback(cb, PlaybackReport{completedText: "这次的报价算好了。"}, true)
	q := &Turn{ID: "question", Transcript: "免赔额是什么意思？"}
	e.quoteRecoveryPrompt(q)
	e.noteQuotePlayback(q, PlaybackReport{SpokenText: "免赔额是自己承担的损失金额。"}, false)
	tail := strings.Join(d.unheardCoverage(), "")
	for _, s := range []string{"三者险400万", "1440元", "车损险55万", "2510元"} {
		if !strings.Contains(tail, s) {
			t.Fatalf("missing revised %s in %q, total=%+v", s, tail, d.total)
		}
	}
	for _, s := range []string{"200万", "1100元", "2500元", "3600元"} {
		if strings.Contains(tail, s) {
			t.Fatalf("old amount %s in %q", s, tail)
		}
	}
	if !d.total.pending || d.total.amount != "3950" {
		t.Fatalf("wrong revised total %+v", d.total)
	}
	d.total.owner = "retry"
	replay := &Turn{ID: "retry", quoteDelivery: d, quoteDeliveryEpoch: d.epoch}
	parts := d.unheardCoverage()
	e.noteQuotePlayback(replay, PlaybackReport{completedText: parts[0]}, true)
	if remaining := d.unheardCoverage(); len(remaining) != 1 || remaining[0] != parts[1] || !d.total.pending {
		t.Fatalf("second interruption lost the outstanding items: %v, %+v", remaining, d.total)
	}
}

func TestRevisedBreakdownDirections(t *testing.T) {
	if !readyRequested("其他都不变，帮我重新报价。算完先说一声算好了。") {
		t.Fatal("missed the caller's request for a completion announcement")
	}
	e, _ := interruptedPlan(t)
	snap, _ := e.memorySnapshot()
	e.stageQuoteRequest(&Turn{ID: "edit", Transcript: "把三者改成四百万。"}, map[string]any{"三者险": "400万"}, nil, snap)
	e.rememberQuoteScope(&Turn{Transcript: "只说总价。"})
	if e.tools.quoteRevision.ResumeBreakdown {
		t.Fatal("an explicit price-only direction must override the pending breakdown")
	}
}

func TestRevisedCoverageScopeBoundaries(t *testing.T) {
	for _, tc := range []struct {
		kind string
		want bool
	}{
		{"interrupted", true}, {"paused", false}, {"cancelled", false}, {"complete", false}, {"superseded", false}, {"price-only", false}, {"single-price", false}, {"other-task", false}, {"explicit-direction", true}, {"narrow-after-submit", false}, {"draft-edited", true},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			e, initial := interruptedPlan(t)
			d := initial.quoteDelivery
			edit := &Turn{ID: "edit", Transcript: "改一下保额"}
			switch tc.kind {
			case "paused", "cancelled", "complete", "superseded":
				d.status = tc.kind
			case "price-only":
				edit.Transcript = "调高保额，只说总价。"
			case "single-price":
				d.sections = []quoteSection{{Selected: true, Text: "三者险方案总保费是3600元。"}}
			}
			snap, v := e.memorySnapshot()
			e.stageQuoteRequest(edit, map[string]any{"三者险": "400万"}, nil, snap)
			if tc.kind == "draft-edited" {
				e.stageQuoteRequest(&Turn{ID: "edit2", Transcript: "再改一项。"}, map[string]any{"三者险": "300万"}, nil, snap)
			}
			pending := e.tools.quoteRevision
			e.tools.confirmedRevision = pending.ID
			e.tools.quoteRevision = nil
			confirm := &Turn{ID: "confirm", Transcript: "其他不变。"}
			e.tools.bindRevisedBreakdown(pending, "new", confirm)
			next := &tools.Task{ID: "new", Tool: d.task.Tool, Request: tools.Request{Memory: snap, MemoryVersion: v}, Result: tools.Result{Output: []byte(`{"status":"quote","total":3300,"lines":[{"coverage":"玻璃险","choice":"国产","premium":3300},{"coverage":"车损险","choice":"不投保","premium":0}]}`)}}
			if tc.kind == "other-task" {
				next.ID = "different"
			}
			if tc.kind == "explicit-direction" || tc.kind == "narrow-after-submit" {
				e.tools.latest = map[string]string{"quote_total": next.ID}
				e.tools.tasks = map[string]*tools.Task{next.ID: next}
				q := &Turn{Transcript: "再讲方案的保障范围。"}
				if tc.kind == "narrow-after-submit" {
					q.Transcript = "还是只报总价吧。"
				}
				e.rememberQuoteScope(q)
			}
			cb := &Turn{ID: "cb", QuoteResult: true, originRequest: confirm.Transcript}
			e.startQuoteDelivery(next, cb)
			e.noteQuotePlayback(cb, PlaybackReport{SpokenText: "合计3300元。"}, false)
			e.noteQuotePlayback(cb, PlaybackReport{}, true)
			got := strings.Join(cb.quoteDelivery.unheardCoverage(), "")
			if strings.Contains(got, "车损险") || strings.Contains(got, "国产，保费3300元") != tc.want || (got != "" && !tc.want) {
				t.Errorf("unexpected recovery %q", got)
			}
		})
	}
}

// An item premium may equal the whole quote. Only the last scripted span
// tells the caller the total, even when both spans say the same number.
func TestRevisedLinePremiumIsNotTotalReceipt(t *testing.T) {
	e, original := freeQuote(t)
	task := original.quoteDelivery.task
	task.Result.Output = []byte(`{"status":"quote","total":3300,"lines":[{"coverage":"玻璃险","choice":"国产","premium":3300}]}`)
	e.tools.readoutScope = quoteScopeRequestState{task: task.ID, revisedBreakdown: true}
	cb := &Turn{ID: "revision", QuoteResult: true}
	e.startQuoteDelivery(task, cb)
	d := cb.quoteDelivery
	cb.Scripted = true
	const premium = "玻璃险国产，保费3300元。"
	const total = "这份方案的总保费是3300元。"
	cb.Readout = premium + total
	if got := strings.Join(d.unheardCoverage(), ""); got != premium || d.total.amount != "3300" {
		t.Fatalf("unexpected fixture: %q %+v", got, d.total)
	}
	e.noteQuotePlayback(cb, PlaybackReport{SpokenText: cb.Readout, completedText: premium}, true)
	if d.coverageRemaining() != 0 || !d.total.pending || d.total.heardBy != "" || d.status != "interrupted" {
		t.Fatalf("cut before total retired its receipt: coverage=%d status=%s total=%+v", d.coverageRemaining(), d.status, d.total)
	}
	retry := &Turn{ID: "retry", Scripted: true, QuoteResult: true, Readout: total, quoteDelivery: d, quoteDeliveryEpoch: d.epoch}
	d.total.owner = retry.ID
	e.noteQuotePlayback(retry, PlaybackReport{SpokenText: total}, false)
	if d.total.pending || d.total.heardBy != retry.ID || d.status != "complete" {
		t.Fatalf("missed the replayed total: %+v", d.total)
	}
}
