package duplex

import (
	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider"
	"testing"
)

func TestRepriceClosesOnlyItsStagedEdit(t *testing.T) {
	for _, mode := range []string{"same edit", "wrong owner", "missing confirmation", "question", "different receipt", "compound", "stale turn", "different revision", "client"} {
		t.Run(mode, func(t *testing.T) {
			e, p := splitQuoteStage(t, "三项都按共享保额加上。", splitSharedArgs)
			p.turn.Transcript = p.turn.interruption.Request
			e.history = []provider.Message{{Role: provider.RoleUser, Content: p.turn.Transcript}}
			p.turn.interruption = nil
			p.turn.separateRecovery = false
			p.server = true
			e.tracker = NewTracker(&e.gen)
			turn := e.tracker.Begin("然后重新报个总价。", false)
			turn.commit(func(any) {})
			rev := e.tools.quoteRevision
			_, out := e.prepareQuoteRevision(turn, revisionCall(confirmationArgs(rev.ID, "confirm")))
			if out != "" {
				t.Fatal(out)
			}
			turn.interruption = &live.InterruptionContext{ItemID: p.turn.ID, Revision: p.turn.Revision, Request: p.turn.Transcript, Segment: "好的，三者、"}
			turn.separateRecovery = true
			e.enqueueSpeech(live.InterruptionContext{ItemID: "other", Request: "解释保额。"})
			if mode == "compound" {
				p.turn.Transcript += "同时解释保额。"
				turn.interruption.Request = p.turn.Transcript
			}
			e.enqueueSpeech(*turn.interruption)
			o := e.obligations.next()
			o.interruptedBy, o.interruptedByRevision = turn.ID, turn.Revision
			next := &pendingResponse{turn: turn}
			e.continuations = []*pendingResponse{p, next}
			switch mode {
			case "wrong owner":
				o.interruptedBy = "prior"
			case "missing confirmation":
				e.tools.confirmedRevision = ""
			case "question":
				turn.Transcript = "然后重新报个总价？"
			case "different receipt":
				p.outputs[p.calls[0].ID] = "other"
			case "stale turn":
				e.tracker.Begin("继续", false)
			case "different revision":
				p.turn.Revision++
			case "client":
				p.server = false
			}
			e.retireConfirmedStage(turn, rev)
			e.retireConfirmedStage(turn, rev)
			if mode == "same edit" {
				if len(e.continuations) != 1 || e.continuations[0] != next || len(e.obligations.stack) != 1 || e.obligations.next().checkpoint.ItemID != "other" || len(e.history) < 2 || e.history[len(e.history)-1].ToolCallID != p.calls[0].ID {
					t.Fatal("did not keep only independent speech and confirmed task")
				}
			} else if len(e.continuations) != 2 || len(e.obligations.stack) != 2 {
				t.Fatal("removed unrelated speech")
			}
		})
	}
}

// The caller can finish requesting a reprice while the preceding edit is
// queued behind another answer, before any readback reaches the speaker.
func TestRepriceBeforeStageSpeech(t *testing.T) {
	for _, mode := range []string{"queued", "other revision", "not submitted", "question", "stale receipt", "compound edit", "different origin", "claimed"} {
		t.Run(mode, func(t *testing.T) {
			e, p := splitQuoteStage(t, "三项都按共享保额加上。", splitSharedArgs)
			p.server = true
			p.turn.Transcript = p.turn.interruption.Request
			p.turn.interruption = nil
			p.turn.separateRecovery = false
			p.turn.commit(func(any) {})
			e.history = []provider.Message{{Role: provider.RoleUser, Content: p.turn.Transcript}}
			e.tracker = NewTracker(&e.gen)
			tail := e.tracker.Begin("然后重新报个总价。", false)
			tail.commit(func(any) {})
			ts := e.tools
			rev := ts.quoteRevision
			_, out := e.prepareQuoteRevision(tail, revisionCall(confirmationArgs(rev.ID, "confirm")))
			if out != "" {
				t.Fatal(out)
			}
			ts.quoteTaskID, ts.quoteTaskRevision, ts.quoteTaskSingleRevision = "active", ts.quoteRevisionSerial, true
			e.enqueueSpeech(live.InterruptionContext{ItemID: "old", Request: "解释一下保险责任。"})
			next := &pendingResponse{turn: tail}
			e.continuations = []*pendingResponse{p, next}
			switch mode {
			case "other revision":
				ts.quoteTaskRevision++
			case "not submitted":
				ts.quoteTaskID = ""
			case "question":
				tail.Transcript = "然后重新报个总价？"
			case "stale receipt":
				p.outputs[p.calls[0].ID] = "other"
			case "compound edit":
				p.turn.Transcript += "也解释一下保额。"
			case "different origin":
				p.turn.ID = "other"
			case "claimed":
				p.turn.AppendResponse("这项是")
			}
			e.retireConfirmedStage(tail, rev)
			if len(e.obligations.stack) != 1 || e.obligations.next().checkpoint.ItemID != "old" {
				t.Fatal("lost unrelated answer")
			}
			if mode == "queued" {
				if len(e.continuations) != 1 || e.continuations[0] != next || len(e.history) < 2 || e.history[len(e.history)-1].ToolCallID != p.calls[0].ID {
					t.Fatal("obsolete readback blocks new confirmation")
				}
			} else if len(e.continuations) != 2 {
				t.Fatal("removed unrelated speech")
			}
		})
	}
}
