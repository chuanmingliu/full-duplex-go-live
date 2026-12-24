package duplex

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/chuanmingliu/golive/internal/tools"
)

const waitForTwoPrices = "好的，我等您报两个价格。"

func confirmedComparison(t *testing.T) (*Engine, *tools.Task, *Turn) {
	t.Helper()
	e, task, turn := repeatedPlan(t)
	e.opts.Delegation = ""
	e.opts.Cfg.Duplex.InterruptionRecovery = true
	e.opts.Cfg.Duplex.QuoteInterruptionRecovery = true
	e.speechEndAt = time.Now()
	task.Request.Arguments = json.RawMessage(`{"configs":[{"三者险":"300万"},{"三者险":"400万"}]}`)
	task.Result.Output = json.RawMessage(`{"status":"quote","currency":"CNY","total":10541,"lines":[],"variants":[{"label":"300万","total":10541},{"label":"400万","total":10922}]}`)
	e.tools.origins[task.ID] = taskOrigin{turnID: "item_13", request: "没有其他调整。", speechEndAt: time.Now().Add(-11 * time.Second)}
	e.tools.recent[task.Tool.Name] = recentCall{id: task.ID, args: string(task.Request.Arguments), at: time.Now().Add(-11 * time.Second)}
	delete(e.tools.ackPending, task.ID)
	turn.Transcript = "就这两个保额对比。"
	turn.markCompletedNaturally()
	return e, task, turn
}

func TestQuoteWaitReadyComparisonDirectCallback(t *testing.T) {
	for _, text := range []string{waitForTwoPrices, "您算好告诉我。", "我等你报2个价格。", "我等您。"} {
		t.Run(text, func(t *testing.T) {
			e, task, _ := confirmedComparison(t)
			e.userOpen = true
			e.onTaskDone(task)
			e.specTurn = e.beginCallerTurn(text, true)
			e.userOpen = false
			if !e.handleExplicitQuote(text) {
				t.Fatal("ready comparison sent back to provider")
			}
			if got := e.lastCommitted; !got.ackOnly || got.Transcript != text || !e.recordedUser[got.ID] || e.specTurn != nil {
				t.Fatal("lost caller attribution or retained a replayable wait")
			}
			if e.tools.delivered != 1 || len(e.tools.deliveries) != 0 || e.tools.quoteRevision != nil || e.tools.lastResult != task || e.tools.quoteRevisionSerial != 1 || !e.tracker.Current().QuoteResult {
				t.Fatalf("callback was replaced: deliveries=%d revision=%+v result=%v", e.tools.delivered, e.tools.quoteRevision, e.tracker.Current().QuoteResult)
			}
		})
	}
}

func TestQuoteWaitComparisonCannotReopenDraft(t *testing.T) {
	for _, ready := range []bool{false, true} {
		e, task, _ := confirmedComparison(t)
		e.userOpen = true
		if ready {
			e.onTaskDone(task)
		}
		for _, text := range []string{waitForTwoPrices, "您算好告诉我。", "那我等你报这两档的价格。"} {
			turn := e.tracker.Begin(text, false)
			e.commitTurn(turn)
			if reply := e.directQuoteReply(turn); reply == "" || !turn.ackOnly {
				t.Fatalf("wait %q routed to model (ready=%v)", text, ready)
			}
			// A provider may have emitted a tool call before the final wait was classified.
			_, id, coalesced := e.submitTask(backendJob{turn: turn}, provider.ToolCall{ID: "retry", Name: task.Tool.Name, Arguments: string(task.Request.Arguments)}, task.Tool)
			if id != "" || coalesced == nil || coalesced.task != task || e.tools.quoteRevision != nil || e.tools.quoteRevisionSerial != 1 || task.Cancelled() {
				t.Fatalf("reopened confirmed comparison: %q", text)
			}
		}
	}
}

func TestQuoteWaitKeepsIndependentWork(t *testing.T) {
	e, task, _ := confirmedComparison(t)
	e.userOpen = true
	e.onTaskDone(task)
	for _, text := range []string{"好的，我等您报三个价格。", "好的，我等您报两个价格，另外免赔额是什么意思？", "您算好告诉我，车损险取消。", "不要等了，暂停报价。", "我等您报两个价格，换成两百万和三百万。", "医保外怎么算？"} {
		if e.handleExplicitQuote(text) || e.waitingQuoteID(&Turn{Transcript: text}) != "" {
			t.Errorf("swallowed change or question: %s", text)
		}
	}
	e.pendingInterruption = &live.InterruptionContext{ItemID: "other", Request: "保额是什么意思？"}
	if e.handleExplicitQuote(waitForTwoPrices) || e.pendingInterruption == nil {
		t.Fatal("lost interrupted explanation")
	}
	e.pendingInterruption = nil
	e.enqueueSpeech(live.InterruptionContext{ItemID: "other", Request: "免赔额是什么意思？"})
	if e.handleExplicitQuote(waitForTwoPrices) || !e.obligations.pending() {
		t.Fatal("bypassed the obligation queue")
	}
	e.obligations.stack = nil
	e.tools.quoteRevisionSerial++
	if e.handleExplicitQuote(waitForTwoPrices) || e.waitingQuoteID(&Turn{Transcript: waitForTwoPrices}) != "" {
		t.Fatal("stale comparison reused")
	}
}
