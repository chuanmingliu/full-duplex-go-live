package duplex

import (
	"strings"
	"testing"

	"github.com/chuanmingliu/golive/internal/live"
)

func splitQuoteStage(t *testing.T, edit, args string) (*Engine, *pendingResponse) {
	t.Helper()
	e := comparisonChoiceEngine()
	options := e.quoteSchema().Options
	options["乘客责任险"] = []string{"5万", "10万", "20万"}
	options["司机责任险"] = []string{"5万", "10万", "20万"}
	options[driverMedical] = []string{"共享保额", "10万"}
	options[passengerMedical] = []string{"共享保额", "10万"}
	p := stagePromptTest(t, e, "然后重新报个总价。", args)
	p.turn.interruption = &live.InterruptionContext{ItemID: "previous-edit", Request: edit}
	p.turn.separateRecovery = true
	return e, p
}

const splitSharedArgs = `{"config":{"医保外用药责任险-三者":"共享保额","医保外用药责任险-司机":"共享保额","医保外用药责任险-乘客":"共享保额"}}`

func TestSplitQuoteReadback(t *testing.T) {
	for _, tc := range []struct{ edit, args, want string }{
		{"三项，都按共享保额加上。", splitSharedArgs, "三者、司机和乘客的医保外用药都按共享保额。"},
		{"三者险改成四百万。", `{"config":{"三者险":"400万"}}`, "三者险按400万，"},
		{"医保外用药，我想按共享保额加上。", `{"config":{"三者险":"100万","医保外用药责任险-三者":"共享保额"}}`, "三者险按100万，三者的医保外用药按共享保额。"},
		{"乘客责任险改成十万。", `{"config":{"乘客责任险":"10万"}}`, "乘客责任险按10万，"},
		{"司机责任险调到五万，乘客责任险改成二十万。", `{"config":{"乘客责任险":"20万","司机责任险":"5万"}}`, "司机责任险按5万，乘客责任险按20万，"},
	} {
		t.Run(tc.edit, func(t *testing.T) {
			e, p := splitQuoteStage(t, tc.edit, tc.args)
			rev := e.tools.quoteRevision
			before, v := e.memorySnapshot()
			want := tc.want + "还有其他保障要调整吗？"
			if got := e.quotePromptReply(p); got != want {
				t.Fatalf("readback=%q want=%q", got, want)
			}
			if after, w := e.memorySnapshot(); v != w || string(before) != string(after) || e.tools.quoteRevision != rev || e.tools.confirmedRevision != "" || len(e.tools.tasks) != 0 {
				t.Fatal("readback changed pricing")
			}
			_, reply := e.prepareQuoteRevision(p.turn, revisionCall(confirmationArgs(rev.ID, "confirm")))
			if !strings.Contains(reply, "awaiting_confirmation") {
				t.Fatal("same-turn consent permitted", reply)
			}
			_, reply = e.prepareQuoteRevision(&Turn{ID: "consent", Transcript: "没有了，就按这个算。"}, revisionCall(confirmationArgs(rev.ID, "confirm")))
			if reply != "" || e.tools.confirmedRevision != rev.ID {
				t.Fatal("lost later consent", reply)
			}
		})
	}
}

func TestSplitQuoteReadbackRejectsUnverifiedScope(t *testing.T) {
	for _, mode := range []string{"question", "other-edit", "partial", "completed", "missing-item", "wrong-turn", "unsupported", "different-tier", "missing-rider", "stale-plan", "stale-memory", "wrong-receipt", "other-task", "previous-question", "waiter", "active-work", "unclear", "unresolved"} {
		t.Run(mode, func(t *testing.T) {
			e, p := splitQuoteStage(t, "三项，都按共享保额加上。", splitSharedArgs)
			cp := p.turn.interruption
			switch mode {
			case "question":
				p.turn.Transcript += "免赔额是什么意思？"
			case "other-edit":
				p.turn.Transcript += "再去掉车损险。"
			case "partial":
				cp.Segment = "刚才说的"
			case "completed":
				cp.Completed = "三项都要。"
			case "missing-item":
				cp.ItemID = ""
			case "wrong-turn":
				p.turn.ID = "not-the-stage"
			case "unsupported":
				delete(e.quoteSchema().Options, driverMedical)
			case "different-tier":
				e, p = splitQuoteStage(t, "乘客责任险改成五万。", `{"config":{"乘客责任险":"10万"}}`)
			case "missing-rider":
				e, p = splitQuoteStage(t, cp.Request, `{"config":{"医保外用药责任险-三者":"共享保额"}}`)
			case "stale-plan":
				e.tools.quoteBrief.Version++
			case "stale-memory":
				e.tools.memory.Patch([]byte(`{"vehicle":{"value":80000}}`))
			case "wrong-receipt":
				p.outputs["stage"] = revisionReply("awaiting_confirmation", clarifyQuoteReply, e.tools.quoteRevision)
			case "other-task":
				p.calls[0].Name = "lookup"
			case "previous-question":
				cp.Request += "保障有哪些？"
			case "waiter":
				e.waitingAnswer = &toolWaitingAnswer{caller: p.turn, text: "另一段话。"}
			case "active-work":
				e.obligations.stack = []*speechObligation{{checkpoint: live.InterruptionContext{ItemID: "other", Request: "保额是什么意思？"}}}
			case "unclear":
				cp.Request = "三项按共享保额还是十万。"
			case "unresolved":
				e.tools.unresolvedQuoteRequests = []unresolvedQuoteRequest{{ID: "another"}}
			}
			if got := e.quotePromptReply(p); got != "" {
				t.Fatalf("unexpected readback %q", got)
			}
		})
	}
}
