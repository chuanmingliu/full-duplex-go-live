package duplex

import (
	"strings"
	"testing"

	"github.com/chuanmingliu/golive/internal/tools"
)

func queuedStatusComparison(t *testing.T, ready bool) (*Engine, *tools.Task) {
	t.Helper()
	e, task, _ := confirmedComparison(t)
	ts := e.tools
	tool := task.Tool
	tool.Speech = &tools.QuoteSpeech{ConfirmRevisions: true}
	ts.byName = map[string]tools.Tool{tool.Name: tool}
	ts.confirmedRevision = "revision-1"
	if ts.memory == nil {
		ts.memory = tools.NewMemory(nil)
	}
	task.Request.Memory, task.Request.MemoryVersion = e.memorySnapshot()
	e.userOpen = true
	if ready {
		e.onTaskDone(task)
	}
	if e.currentQuoteTask() != task || !e.confirmsQuoteRevisions() {
		t.Fatal("missing comparison")
	}
	return e, task
}

func TestUnclearComparisonStatusPreservesResult(t *testing.T) {
	for _, ready := range []bool{false, true} {
		for _, text := range []string{"你算好，抱我？", "您核算完了，找我？"} {
			e, task := queuedStatusComparison(t, ready)
			ts := e.tools
			if e.handleExplicitQuote(text) {
				t.Fatalf("uncertain question %q consumed silently", text)
			}
			turn := e.tracker.Begin(text, false)
			e.commitTurn(turn)
			for _, args := range []string{string(task.Request.Arguments), `{"config":{"三者险":"300万"}}`, confirmationArgs("revision-1", "confirm")} {
				call := revisionCall(args)
				call.ID = "retry"
				out, id, joined := e.submitTask(backendJob{turn: turn}, call, task.Tool)
				if id != "" || joined != nil || !strings.Contains(out, "information_only") || ts.quoteRevision != nil || ts.quoteTaskRevision != ts.quoteRevisionSerial || ts.confirmedRevision != "revision-1" || e.currentQuoteTask() != task {
					t.Fatalf("ready=%v %q reopened the comparison %s", ready, text, out)
				}
			}
			if !ready {
				e.onTaskDone(task)
			}
			turn.markCompletedNaturally()
			e.userOpen = false
			e.maybeDeliver()
			if ts.lastResult != task || ts.delivered != 1 || len(ts.deliveries) != 0 || !e.tracker.Current().QuoteResult {
				t.Fatalf("ready=%v: lost comparison after clarifying %q", ready, text)
			}
		}
	}
}

func TestComparisonStatusHandoffAndEdits(t *testing.T) {
	for _, s := range []string{"你算好，报我。", "您算完了报给我价格。", "请问你算好了吗？"} {
		e, task := queuedStatusComparison(t, true)
		e.userOpen = false
		if !e.handleExplicitQuote(s) || e.tools.lastResult != task || e.tools.delivered != 1 {
			t.Fatalf("did not hand off %q", s)
		}
	}
	for _, s := range []string{"你算好，报我，再加上车损。", "你算好，三百万改成四百万。", "别算了，去掉车损险。", "算好了就选三百万。", "算完了，帮我加上医保外用药。"} {
		e, _ := queuedStatusComparison(t, true)
		if e.handleExplicitQuote(s) || e.waitingQuoteID(&Turn{Transcript: s}) != "" {
			t.Fatalf("swallowed %q", s)
		}
		if e.unclearComparisonStatus(&Turn{ID: "change", Transcript: s}) {
			t.Fatalf("blocked explicit change %q", s)
		}
	}
}

func TestFreshComparisonStatusBoundary(t *testing.T) {
	for _, test := range []string{"current", "different task", "cancelled", "stale serial", "single revision", "expired plan", "new draft", "other coverage", "prior clause", "missing receipt", "failed"} {
		t.Run(test, func(t *testing.T) {
			e, task := queuedStatusComparison(t, true)
			ts := e.tools
			turn := &Turn{ID: "followup", Transcript: "你算好，抱我？"}
			switch test {
			case "different task":
				ts.quoteTaskID = "newer"
			case "cancelled":
				task.Cancel()
			case "stale serial":
				ts.quoteRevisionSerial++
			case "single revision":
				ts.quoteTaskSingleRevision = true
			case "expired plan":
				task.Request.QuotePlanVersion++
			case "new draft":
				ts.quoteRevision = &pendingQuoteRevision{ID: "revision-2"}
			case "other coverage":
				turn.Transcript = "你算好，驾乘险也加上。"
			case "prior clause":
				turn.questionPrefix = "把三者险调高，"
			case "missing receipt":
				ts.confirmedRevision = ""
			case "failed":
				task.Result.Output = []byte(`{"status":"error"}`)
			}
			if e.unclearComparisonStatus(turn) != (test == "current") {
				t.Fatalf("unexpected status classification for %s", test)
			}
		})
	}
}
