package duplex

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/tools"
)

func repeatedPlan(t *testing.T) (*Engine, *tools.Task, *Turn) {
	t.Helper()
	e, task, _, turn := coalescedQuote(t)
	task.Request.Arguments = json.RawMessage(`{"config":{"三者险":"300万","车损险":true}}`)
	task.Result.Output = json.RawMessage(`{"status":"quote","currency":"CNY","total":10541,"lines":[]}`)
	e.tools.lastResult = &tools.Task{Tool: task.Tool, Result: tools.Result{Output: json.RawMessage(`{"status":"quote","total":11316}`)}}
	e.tools.quoteTaskID = task.ID
	e.tools.quoteTaskRevision = 1
	e.tools.quoteRevisionSerial = 1
	turn.Transcript = "那你算一下三百万的总价。"
	return e, task, turn
}

func TestRepeatTotalRetainsOnlyAuthoritativePrice(t *testing.T) {
	for _, queued := range []bool{false, true} {
		e, task, turn := repeatedPlan(t)
		if queued {
			e.onTaskDone(task)
		}
		for _, text := range []string{"那你算一下三百万的总价。", "三者险三百万的总价是多少？", "帮我报一下，300万的总保费。"} {
			turn.Transcript = text
			for _, cp := range []*live.InterruptionContext{nil, {ItemID: "ack", Request: "没有其他调整，就按这个报总价。"}} {
				turn.interruption = cp
				reply := e.directQuoteReply(turn)
				if reply == "" || strings.ContainsAny(reply, "0123456789元") || strings.Contains(reply, "还在") == queued || e.reusableQuoteID(turn) != task.ID {
					t.Fatalf("queued=%v %q produced %q instead of the task's status", queued, text, reply)
				}
			}
		}
		if !queued {
			e.onTaskDone(task)
		}
		turn.MarkFirstAudioOut()
		turn.markCompletedNaturally()
		delete(e.tools.ackPending, task.ID)
		e.maybeDeliver()
		result := e.tracker.Current()
		if e.tools.delivered != 1 || len(e.tools.deliveries) != 0 || !result.QuoteResult || !strings.Contains(result.Readout, "10541") || strings.Contains(result.Readout, "11316") || e.repeatedTotalTask(turn.Transcript) != "" {
			t.Fatalf("wrong or missing callback: delivered=%d readout=%q", e.tools.delivered, result.Readout)
		}
	}
}

func TestRepeatTotalLeavesOtherRequestsAlone(t *testing.T) {
	e, task, turn := repeatedPlan(t)
	for _, text := range []string{"那你算一下四百万的总价。", "三百万和四百万的总价。", "不要算三百万的总价。", "改成三百万再报总价。", "三百万的总价，免赔额是什么意思？", "三者险多少钱？", "三百万的保额够吗？", "那你算一下三四百万的总价。", "那你算一下3.00万的总价。", "车损险三百万的总价。"} {
		turn.Transcript = text
		if id := e.waitingQuoteID(turn); id != "" {
			t.Fatalf("%q wrongly attached to %s", text, id)
		}
	}
	turn.Transcript = "算一下三百万的总价。"
	task.Request.Arguments = []byte(`{"configs":[{"三者险":"300万"},{"三者险":"400万"}]}`)
	if e.directQuoteReply(turn) != "" {
		t.Fatal("treated a comparison as one plan")
	}
	task.Request.Arguments = []byte(`{}`)
	if e.directQuoteReply(turn) != "" {
		t.Fatal("trusted the caller's limit without a selection")
	}
	task.Request.Memory = []byte(`{"quote":{"三者险":"300万"}}`)
	if e.directQuoteReply(turn) == "" {
		t.Fatal("ignored the active task's saved selection")
	}
	e.tools.quoteRevisionSerial++
	if e.directQuoteReply(turn) != "" {
		t.Fatal("reused superseded task")
	}
}

// Exercise the backend route with a provider that would speak the old price
// if the engine fell back to the model for this repeated request.
func TestRepeatTotalBypassesStaleProvider(t *testing.T) {
	opts := quoteConfig()
	c := newCollector(opts.Cfg.ClientRate)
	q := &blockedRevisionQuote{requests: make(chan tools.Request, 4)}
	e := startQuoteEngine(t, opts, Deps{ASR: newTrailingASR(""), LLM: &oneDeltaLLM{text: "三者险三百万的总价结果已经出来了，一共11316元。"}, Emit: c.emit}, q)
	e.post(func() {
		call := revisionCall(`{"config":{"三者险":"300万","车损险":true}}`)
		e.submitTask(backendJob{turn: e.tracker.Begin("没有其他调整，就按这个报总价。", false)}, call, e.tools.byName[call.Name])
	})
	revisionRequest(t, q)
	e.post(func() {
		turn := e.tracker.Begin("那你算一下三百万的总价。", false)
		e.commitTurn(turn)
		e.startBackend(turn, "caller")
	})
	waitFor(t, "repeat total status", 4*time.Second, func() bool { return strings.Contains(c.allOutput(), "。") })
	if got := c.allOutput(); strings.Contains(got, "元") || !strings.Contains(got, "核算") {
		t.Fatalf("spoke stale price: %s", got)
	}
}

func TestInterruptedTotalWaitNeverBecomesAnAnswer(t *testing.T) {
	for _, ready := range []bool{false, true} {
		e, task, turn := repeatedPlan(t)
		e.opts.Cfg.Duplex.InterruptionRecovery = true
		e.opts.Delegation = ""
		e.deps.LLM = &oneDeltaLLM{text: "一共11316元。"}
		if ready {
			e.onTaskDone(task)
		}
		turn.AppendResponse(e.directQuoteReply(turn))
		if !turn.ackOnly || e.interruptionSnapshot() != nil {
			t.Fatal("partial wait was recoverable")
		}
		if !ready {
			e.onTaskDone(task)
		}
		e.captureInterruption()
		next := e.tracker.Begin("嗯。", false)
		e.commitTurn(next)
		if next.interruption != nil || e.obligations.pending() {
			t.Fatal("wait became a free-form price obligation after task exit")
		}
		next.MarkFirstAudioOut()
		next.markCompletedNaturally()
		delete(e.tools.ackPending, task.ID)
		e.maybeDeliver()
		if e.tools.delivered != 1 || !strings.Contains(e.tracker.Current().Readout, "10541") {
			t.Fatal("callback lost after barge-in")
		}
	}
}

func TestQueuedQuoteRetiresOnlyItsRepeatedTotal(t *testing.T) {
	e, task, turn := repeatedPlan(t)
	e.userOpen = true
	e.enqueueSpeech(live.InterruptionContext{ItemID: "explanation", Request: "免赔额是什么意思？"})
	e.enqueueSpeech(live.InterruptionContext{ItemID: "same", Request: turn.Transcript, Segment: "我在等结果。"})
	e.enqueueSpeech(live.InterruptionContext{ItemID: "other", Request: "那你算一下四百万的总价。"})
	e.onTaskDone(task)
	if e.tools.tasks[task.ID] != nil || !e.drainObligations() || len(e.obligations.stack) != 2 || e.obligations.stack[0].checkpoint.ItemID != "explanation" || e.obligations.stack[1].checkpoint.ItemID != "other" {
		t.Fatal("lost another explanation or retained a duplicate wait")
	}
}

func TestInterruptedStatusHasNoUnfinishedAnswer(t *testing.T) {
	e, _, turn := repeatedPlan(t)
	e.opts.Cfg.Duplex.InterruptionRecovery = true
	turn.Transcript = "报价算好了吗？"
	reply := e.directQuoteReply(turn)
	turn.AppendResponse(reply)
	if reply == "" || !turn.ackOnly || e.interruptionSnapshot() != nil {
		t.Fatalf("status became an independent answer: %q", reply)
	}
}
