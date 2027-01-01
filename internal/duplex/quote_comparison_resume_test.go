package duplex

import (
	"strings"
	"testing"
)

func cutPreparedComparison(t *testing.T) (*Engine, []string) {
	t.Helper()
	e := quotedTierEngine()
	task := e.tools.lastResult
	task.Request.Arguments = []byte(`{"configs":[{"三者险":"300万"},{"三者险":"400万"}]}`)
	task.Result.Output = []byte(strings.Replace(tierReceipt, `"variants":[`, `"variants":[{"change":{"三者险":"300万"},"selection":{"三者险":"300万","车损险":true},"total":1450,"lines":[{"coverage":"三者险","choice":"300万","premium":205.3},{"coverage":"车损险","premium":1244.7}]},`, 1))
	parts := e.confirmedComparisonReadout(task, "没有其他调整，就这三个保额比一下。")
	if len(parts) != 3 {
		t.Fatalf("expected a validated three-tier comparison, got %q", parts)
	}
	cb := &Turn{ID: "cb", QuoteResult: true, Scripted: true, Readout: strings.Join(parts, "")}
	e.tools.lastResultTurn, e.tools.lastResultComplete, e.tools.lastResultCut = cb.ID, false, true
	e.startQuoteDelivery(task, cb)
	cb.quoteDelivery.preparedComparison = true
	e.noteQuotePlayback(cb, PlaybackReport{SpokenText: "三者"}, true)
	return e, parts
}

func TestInterruptedComparisonResumesOnlyUnfinishedSections(t *testing.T) {
	e, parts := cutPreparedComparison(t)
	d := e.tools.quoteDelivery
	ask := &Turn{ID: "ask", Transcript: "你算好，抱我？"}
	if got := e.directQuoteReply(ask); got != strings.Join(parts, "") || !ask.resumedReadout || ask.quoteDelivery != d || ask.quoteDeliveryEpoch != d.epoch {
		t.Fatalf("resumed comparison = %q, want %q", got, parts)
	}
	e.noteQuotePlayback(ask, PlaybackReport{SpokenText: parts[0] + "三者险300万总价14", completedText: parts[0]}, true)
	next := &Turn{ID: "next", Transcript: "你报吧。"}
	got := e.directQuoteReply(next)
	if got != strings.Join(parts[1:], "") || !next.resumedReadout {
		t.Fatalf("resumed comparison = %q, want %q", got, parts[1:])
	}
	e.noteQuotePlayback(next, PlaybackReport{SpokenText: got}, false)
	if d.status != "complete" || e.interruptedComparison(&Turn{Transcript: "继续报吧。"}) != "" {
		t.Fatal("a completed comparison must not be resumed")
	}
}

func TestInterruptedComparisonRejectsOtherIntent(t *testing.T) {
	e, _ := cutPreparedComparison(t)
	for _, text := range []string{"算完赔我？", "别算了", "改成400万", "您报吧？", "你算好，抱我，免赔额呢？", "只报300万", "接着说吧，改成两百万", "现在好了吗？", "好"} {
		turn := &Turn{Transcript: text}
		if got := e.interruptedComparison(turn); got != "" || turn.quoteDelivery != nil {
			t.Errorf("%s unexpectedly resumed %q", text, got)
		}
	}
}

func TestInterruptedComparisonRejectsStaleOrUnprepared(t *testing.T) {
	for name, mutate := range map[string]func(*Engine, *Turn){
		"cancelled":            func(e *Engine, q *Turn) { e.tools.lastResult.Cancel() },
		"paused":               func(e *Engine, q *Turn) { e.tools.quoteDelivery.status = "paused" },
		"queued":               func(e *Engine, q *Turn) { e.tools.latest["quote_total"] = "new" },
		"pending confirmation": func(e *Engine, q *Turn) { e.tools.quoteRevision = &pendingQuoteRevision{} },
		"unconfirmed":          func(e *Engine, q *Turn) { e.tools.confirmedRevision = "" },
		"plan":                 func(e *Engine, q *Turn) { e.tools.lastResult.Request.QuotePlanVersion++ },
		"unprepared":           func(e *Engine, q *Turn) { e.tools.quoteDelivery.preparedComparison = false },
		"disabled":             func(e *Engine, q *Turn) { e.opts.Cfg.Duplex.QuoteInterruptionRecovery = false },
		"revision":             func(e *Engine, q *Turn) { e.tools.quoteRevisionSerial++ },
		"task":                 func(e *Engine, q *Turn) { e.tools.quoteTaskID = "new" },
		"turn":                 func(e *Engine, q *Turn) { e.tools.lastResultTurn = "new" },
		"epoch": func(e *Engine, q *Turn) {
			q.quoteDelivery = e.tools.quoteDelivery
			q.quoteDeliveryEpoch = q.quoteDelivery.epoch + 1
		},
		"no cut":   func(e *Engine, q *Turn) { e.tools.quoteDelivery.interruptions = 0 },
		"waiting":  func(e *Engine, q *Turn) { q.waitingTask = "different" },
		"scripted": func(e *Engine, q *Turn) { q.Scripted = true },
	} {
		t.Run(name, func(t *testing.T) {
			e, _ := cutPreparedComparison(t)
			turn := &Turn{Transcript: "你接着报吧。"}
			mutate(e, turn)
			if got := e.interruptedComparison(turn); got != "" {
				t.Fatalf("unexpectedly resumed %q", got)
			}
		})
	}
}
