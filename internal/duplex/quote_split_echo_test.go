package duplex

import (
	"strings"
	"testing"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider"
)

func TestSplitRiderEchoReceipt(t *testing.T) {
	const cut = "好的，医保外用药三项都按共享保额加上。"
	const spoken = "好嘞，三者的医保外用药按共享保额、司机和乘客的医保外用药也按共享保额，给您重新算一下。"
	const question = "还有其他保障要调整吗？"
	const readback = "三者、司机和乘客的医保外用药都按共享保额。" + question
	for _, tc := range []struct {
		name, segment, draft, echo string
		played, retire             bool
		prompt                     string
	}{
		{"complete", cut, "", spoken, true, true, question},
		{"only cut", cut, "", "", false, true, readback},
		{"question draft", cut, "您看还有其他要调整的吗？", spoken, true, true, question},
		{"cut again", cut, "", spoken, false, true, readback},
		{"different order", cut, "", "司机的医保外用药按共享保额，乘客和三者的医保外用药也按共享保额。", true, true, question},
		{"scope changed", "好的，医保外用药两项都按共享保额加上。", "", spoken, true, false, ""},
		{"limit changed", "好的，医保外用药三项都按10万加上。", "", spoken, true, false, ""},
		{"question in cut", "医保外用药三项都按共享保额加上，您知道怎么理赔吗？", "", spoken, true, false, ""},
		{"draft explanation", cut, "免赔额是您自行承担的部分。", spoken, true, false, ""},
		{"draft question", cut, "车损险也要改吗？", spoken, true, false, ""},
		{"compound draft", "三项医保外用药都按共享保额加上，", "先解释一下免赔额。您看还有其他要调整的吗？", spoken, true, false, ""},
		{"repeated scope", cut, "", strings.Replace(spoken, "司机和乘客", "司机和三者", 1), true, true, ""},
		{"missing scope", cut, "", strings.Replace(spoken, "司机和乘客", "司机", 1), true, true, ""},
		{"other amount", cut, "", strings.Replace(spoken, "也按共享保额", "也按十万", 1), true, true, ""},
		{"mixed speech", cut, "", spoken + "三者险也要调整吗？", true, true, ""},
		{"mixed instruction", cut, "", spoken, false, false, ""},
		{"wrong receipt", cut, "", spoken, false, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, p := newLateContinuationTest(t)
			e.tools = comparisonChoiceEngine().tools
			e.opts.Cfg.Duplex.InterruptionRecovery = true
			opts := e.quoteSchema().Options
			opts[driverMedical], opts[passengerMedical] = []string{"共享保额"}, []string{"共享保额"}
			p.turn = e.tracker.Begin("然后重新报个总价。", false)
			cp := &live.InterruptionContext{ItemID: "edit", Revision: 1, Request: "三项都按共享保额加上。", Segment: tc.segment, Draft: tc.draft}
			if tc.name == "mixed instruction" {
				cp.Request += "还有免赔额怎么算？"
			}
			p.turn.interruption = cp
			e.commitTurn(p.turn)
			if !e.obligations.pending() {
				t.Fatal("edit not queued")
			}
			p.turn.AppendResponse(tc.echo)
			call := revisionCall(splitSharedArgs)
			call.ID = "stage"
			p.calls = []provider.ToolCall{call}
			before, v := e.memorySnapshot()
			_, out := e.prepareQuoteRevision(p.turn, call)
			rev := e.tools.quoteRevision
			if rev == nil || !strings.Contains(out, quoteRevisionSaved) {
				t.Fatal(out)
			}
			if tc.name == "wrong receipt" {
				out = revisionReply("awaiting_confirmation", clarifyQuoteReply, rev)
			}
			p.outputs = map[string]string{call.ID: out}
			e.retireCoveredEdit(p)
			if tc.played {
				p.turn.SetSpoken(tc.echo)
				p.turn.markCompletedNaturally()
			}
			if e.obligations.pending() == tc.retire {
				t.Fatalf("pending=%v want retired=%v", e.obligations.pending(), tc.retire)
			}
			if got := e.quotePromptReply(p); got != tc.prompt {
				t.Fatalf("prompt=%q want %q", got, tc.prompt)
			}
			if after, w := e.memorySnapshot(); v != w || string(before) != string(after) || e.tools.quoteRevision != rev || e.tools.confirmedRevision != "" || len(e.tools.tasks) != 0 {
				t.Fatal("altered quote or consent")
			}
			if tc.name == "complete" {
				confirm := revisionCall(confirmationArgs(rev.ID, "confirm"))
				if _, out := e.prepareQuoteRevision(p.turn, confirm); !strings.Contains(out, "awaiting_confirmation") {
					t.Fatal("same-turn confirmation")
				}
				if _, out := e.prepareQuoteRevision(&Turn{ID: "later", Transcript: "没有了，就按这些算。"}, confirm); out != "" || e.tools.confirmedRevision != rev.ID {
					t.Fatal("no later confirmation")
				}
			}
		})
	}
}
