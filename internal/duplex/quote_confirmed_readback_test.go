package duplex

import (
	"strings"
	"testing"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider"
)

func TestSubmittedRepriceRetiresDequeuedReadback(t *testing.T) {
	for _, mode := range []string{
		"during edit", "during question", "pending unrelated", "different origin", "new revision",
		"new owner", "changed speech", "question", "compound", "new task", "missing task", "unconfirmed", "client",
		"changed receipt", "stale turn", "model readback", "unplayed draft", "wrong request",
	} {
		t.Run(mode, func(t *testing.T) {
			e, p := newLateContinuationTest(t)
			e.opts.Cfg.Duplex.InterruptionRecovery = true
			e.tools = comparisonChoiceEngine().tools
			options := e.quoteSchema().Options
			options[driverMedical], options[passengerMedical] = []string{"共享保额"}, []string{"共享保额"}
			p.turn = e.tracker.Begin("三项都按共享保额加上。", false)
			e.commitTurn(p.turn)
			call := revisionCall(splitSharedArgs)
			call.ID = "stage"
			_, out := e.prepareQuoteRevision(p.turn, call)
			rev := e.tools.quoteRevision
			if rev == nil || !strings.Contains(out, quoteRevisionSaved) {
				t.Fatal(out)
			}
			p.calls = []provider.ToolCall{call}
			p.outputs = map[string]string{call.ID: out}
			if mode == "client" {
				p.server = false
			}
			if mode == "model readback" {
				p.turn.AppendResponse("我先核对一下。")
			}
			e.startContinuation(p)
			readback := e.tracker.Current()
			if readback == p.turn || readback.continuationOrigin.turnID != p.turn.ID || (readback.quotePrompt == "") != (mode == "model readback") || toolOutputsInHistory(e)[call.ID] != 1 {
				t.Fatalf("missing stage readback %q", readback.quotePrompt)
			}
			edit, question, _ := strings.Cut(readback.quotePrompt, "。")
			next := e.tracker.Begin("然后重新报个总价。", false)
			next.interruption = &live.InterruptionContext{ItemID: readback.ID, Revision: readback.Revision, Request: readback.originalRequest(), Segment: edit + "。", Draft: question}
			cp := next.interruption
			switch mode {
			case "pending unrelated":
				e.enqueueSpeech(live.InterruptionContext{ItemID: "other", Request: "解释一下免赔额。"})
			case "during question":
				cp.Completed, cp.Segment, cp.Draft = cp.Segment, cp.Draft, ""
			case "different origin":
				cp.ItemID = "another continuation"
			case "new revision":
				cp.Revision++
			case "wrong request":
				cp.Request = "三者险改成三百万。"
			case "changed speech":
				cp.Draft += "顺便说一下理赔。"
			case "unplayed draft":
				cp.Draft, cp.Segment = readback.quotePrompt, ""
			case "model readback":
				cp.Segment, cp.Draft = "三者、司机和乘客的医保外用药都按共享保额。", "还有其他保障要调整吗？"
			}
			e.commitTurn(next)
			if !e.obligations.pending() {
				t.Fatal("interruption not queued")
			}
			if _, msg := e.prepareQuoteRevision(next, revisionCall(confirmationArgs(rev.ID, "confirm"))); msg != "" {
				t.Fatal(msg)
			}
			e.tools.quoteTaskSingleRevision = true
			e.tools.quoteTaskID = "task"
			e.tools.quoteTaskRevision = e.tools.quoteRevisionSerial
			queued := e.obligations.next()
			switch mode {
			case "new owner":
				queued.owner = &Turn{ID: "retry"}
			case "question":
				next.Transcript = "然后重新报个总价？"
			case "compound":
				next.Transcript += "也解释一下免赔额。"
			case "new task":
				e.tools.quoteTaskRevision++
			case "missing task":
				e.tools.quoteTaskID = ""
			case "unconfirmed":
				e.tools.confirmedRevision = ""
			case "changed receipt":
				rev.Config[driverMedical] = "10万"
			case "stale turn":
				e.tracker.Begin("等等。", false)
			}
			var unrelated *pendingResponse
			if mode == "pending unrelated" {
				unrelated = &pendingResponse{turn: next}
				e.continuations = []*pendingResponse{unrelated}
			}
			e.retireConfirmedStage(next, rev)
			e.retireConfirmedStage(next, rev)
			switch mode {
			case "during edit", "during question":
				if e.obligations.pending() {
					t.Fatalf("submitted edit still queued for replay: %+v", e.obligations.next().checkpoint)
				}
			case "pending unrelated":
				if len(e.continuations) != 1 || e.continuations[0] != unrelated || len(e.obligations.stack) != 1 || e.obligations.next().checkpoint.ItemID != "other" {
					t.Fatal("lost unrelated work")
				}
			default:
				if len(e.obligations.stack) != 1 || e.obligations.next() != queued {
					t.Fatal("removed unproven readback")
				}
			}
			if toolOutputsInHistory(e)[call.ID] != 1 {
				t.Fatal("stage receipt should be recorded exactly once")
			}
		})
	}
}
