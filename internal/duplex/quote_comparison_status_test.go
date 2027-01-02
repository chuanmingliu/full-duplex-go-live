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

func TestUnclearComparisonStatusReplyLeavesAnnouncementToCallback(t *testing.T) {
	for _, ready := range []bool{false, true} {
		for _, text := range []string{"你算好，抱我？", "您核算完了，找我？"} {
			e, task := queuedStatusComparison(t, ready)
			// ASR speculation can precede tool completion by just one frame.
			turn := e.tracker.Begin(text, true)
			reply := e.directQuoteReply(turn)
			if !turn.ackOnly || reply == "" {
				t.Fatalf("ready=%v: status sent to the model: %q", ready, text)
			}
			guard := e.newQuoteSpeechGuard(turn)
			if !ready {
				e.onTaskDone(task)
			}
			if got := guard.push(reply, true); got != reply || strings.ContainsAny(got, "元块") || strings.Contains(got, "算好了") || strings.Contains(got, "结果到了") {
				t.Fatalf("ready=%v: premature comparison: %q => %q", ready, reply, got)
			}
			if e.currentQuoteTask() != task || len(e.tools.deliveries) != 1 || e.tools.delivered != 0 || e.tools.quoteRevision != nil {
				t.Fatal("status replaced or consumed the callback")
			}
		}
	}
}

func TestUnclearComparisonStatusReplyKeepsOtherWork(t *testing.T) {
	e, _ := queuedStatusComparison(t, false)
	for _, text := range []string{"算完赔我？", "核算好退我？", "你算好，抱我，免赔额是什么？", "您核算完了，帮我加上车损险。", "你算好，别告诉我。", "别算了，去掉车损险。"} {
		turn := &Turn{ID: "followup", Transcript: text}
		if got := e.directQuoteReply(turn); got != "" || turn.ackOnly {
			t.Errorf("consumed independent question or change %q: %q", text, got)
		}
	}
	for _, turn := range []*Turn{
		{ID: "split", Transcript: "你算好，抱我？", questionPrefix: "保额是什么意思？"},
		{ID: "recovery", Transcript: "你算好，抱我？", waitingAnswerFor: &Turn{ID: "prior"}},
	} {
		if got := e.directQuoteReply(turn); got != "" || turn.ackOnly {
			t.Errorf("lost earlier question in %s: %q", turn.ID, got)
		}
	}
	e.tools.quoteRevisionSerial++
	turn := &Turn{ID: "stale", Transcript: "你算好，抱我？"}
	if got := e.directQuoteReply(turn); got != "" || turn.ackOnly {
		t.Fatalf("stale comparison: %q", got)
	}
}
