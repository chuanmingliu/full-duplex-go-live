package duplex

import (
	"testing"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider"
)

// A spoken prompt is a playback receipt only. In particular, assent cannot
// be inferred from a caller rephrasing a proposed change.
func TestRevisionObligationPromptReceipt(t *testing.T) {
	for _, tc := range []struct {
		name, request, spoken string
		settle                bool
	}{
		{"question relying on context", "调到四百万要多少钱？", "三者险按400万，其他保障不变，对吗？", true},
		{"correction", "不是，三者险四百万。", "三者险调成四百万，这样可以吗？", true},
		{"recut proposal", "调四百万多少钱？", "三者险改到400万，其他保障不变，对吗？", true},
		{"revised breakdown pending", "调四百万多少钱？", "三者险按四百万，还有其他保障要调整吗？", true},
		{"different tier", "改成四百万。", "三者险按三百万，这样对吗？", false},
		{"different coverage", "改成四百万。", "司机责任险按四百万，这样对吗？", false},
		{"interrupted", "改成四百万。", "三者险按四百万，", false},
		{"other question", "改成四百万。", "三者险按四百万，您能听清吗？", false},
		{"compound request", "改成四百万。再解释一下免赔额。", "三者险按四百万，对吗？", false},
		{"new stage", "改成四百万。", "三者险按四百万，对吗？", false},
		{"new plan", "改成四百万。", "三者险按四百万，对吗？", false},
		{"other owner", "改成四百万。", "三者险按四百万，对吗？", false},
		{"independent tail", "改成四百万。", "三者险按四百万，对吗？", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := comparisonChoiceEngine()
			stagePromptTest(t, e, tc.request, `{"config":{"三者险":"400万"}}`)
			rev := e.tools.quoteRevision
			cp := live.InterruptionContext{ItemID: "readback", Request: tc.request, Segment: "三者险按400万，其他保障不变。", Draft: "您看还有别的要调整吗？"}
			if tc.name == "independent tail" {
				cp.Draft += "另外，免赔额是自己承担的部分。"
			}
			e.enqueueSpeech(live.InterruptionContext{ItemID: "unrelated", Request: "免赔额是什么？"})
			e.enqueueSpeech(cp)
			switch tc.name {
			case "new stage":
				rev.ID = "different"
			case "new plan":
				e.tools.quoteBrief.Version++
			case "revised breakdown pending":
				rev.ResumeBreakdown = true
			case "other owner":
				e.obligations.next().owner = &Turn{ID: "retry"}
			case "recut proposal":
				o := e.obligations.next()
				o.owner = &Turn{ID: "retry"}
				cp.ItemID = "retry"
				e.enqueueSpeech(cp)
			}
			before, v := e.memorySnapshot()
			follow := &Turn{ID: "follow", Transcript: "按四百万。", interruption: &cp}
			e.finishObligation(follow, tc.spoken)
			e.finishObligation(follow, tc.spoken)
			stack := e.obligations.stack
			if len(stack) == 0 || stack[0].checkpoint.ItemID != "unrelated" || (len(stack) == 1) != tc.settle {
				t.Fatalf("remaining obligations %d, want prompt retired=%t", len(stack), tc.settle)
			}
			if after, w := e.memorySnapshot(); w != v || string(before) != string(after) || e.tools.confirmedRevision != "" || e.tools.quoteRevision != rev || len(e.tools.tasks) != 0 {
				t.Fatal("confirmation speech changed the pending approval")
			}
			if tc.name == "revised breakdown pending" && !rev.ResumeBreakdown {
				t.Fatal("lost the outstanding coverage explanation")
			}
		})
	}
}

func TestRevisionObligationSelectionBeforeReprice(t *testing.T) {
	for _, mode := range []string{"selected", "split", "additional question", "cut explanation", "unrelated product", "stale receipt", "different caller revision", "other coverage", "unheard limit"} {
		t.Run(mode, func(t *testing.T) {
			e, p := newLateContinuationTest(t)
			e.opts.Cfg.Duplex.InterruptionRecovery = true
			e.tools = comparisonChoiceEngine().tools
			options := e.quoteSchema().Options
			options[driverMedical], options[passengerMedical] = []string{"共享保额"}, []string{"共享保额"}
			offer := &live.InterruptionContext{ItemID: "options", Request: "医保外用药，怎么选？", Completed: "医保外用药分三者、司机、乘客三类，均可选共享保额。", Segment: "费用得看报价明细，", Draft: "您想给哪一类加，加多少呢？"}
			edit, args := "三项都按共享保额加上。", splitSharedArgs
			switch mode {
			case "additional question":
				offer.Draft += "什么时候续保？"
			case "cut explanation":
				offer.Segment = "共享保额共用主险额度。"
			case "unrelated product":
				offer.Request = "车损险怎么选？"
			case "other coverage", "unheard limit":
				options["司机责任险"] = []string{"5万", "10万"}
				edit, args = "司机责任险改成十万。", `{"config":{"司机责任险":"10万"}}`
				offer.Request, offer.Completed, offer.Segment, offer.Draft = "司机责任险有哪些档位？", "司机责任险可选五万或十万。", "您想调到多少？", ""
				if mode == "unheard limit" {
					offer.Completed = "司机责任险可选5万或110万。"
				}
			}
			e.enqueueSpeech(live.InterruptionContext{ItemID: "other", Request: "解释一下保额。"})
			choice := e.tracker.Begin(edit, false)
			choice.interruption = offer
			e.commitTurn(choice)
			if o := e.obligations.next(); o == nil || o.checkpoint != *offer {
				t.Fatal("selection prompt was not captured")
			}
			if mode == "different caller revision" {
				e.obligations.next().interruptedByRevision++
			}
			p.turn = choice
			if mode == "split" {
				p.turn = e.tracker.Begin("然后重新报个总价。", false)
				p.turn.interruption = &live.InterruptionContext{ItemID: choice.ID, Revision: choice.Revision, Request: edit, Segment: "三项医保外用药都按共享保额加上，"}
				e.commitTurn(p.turn)
			}
			call := revisionCall(args)
			call.ID = "stage"
			_, out := e.prepareQuoteRevision(p.turn, call)
			rev := e.tools.quoteRevision
			if rev == nil {
				t.Fatal(out)
			}
			if mode == "stale receipt" {
				out = revisionReply("awaiting_confirmation", clarifyQuoteReply, rev)
			}
			p.calls = []provider.ToolCall{call}
			p.outputs = map[string]string{call.ID: out}
			e.retireCoveredEdit(p)
			want := mode == "selected" || mode == "split" || mode == "other coverage"
			stack := e.obligations.stack
			if len(stack) == 0 || stack[0].checkpoint.ItemID != "other" || (len(stack) == 1) != want {
				t.Fatalf("remaining %d, want retired=%t", len(stack), want)
			}
			if rev != e.tools.quoteRevision || e.tools.confirmedRevision != "" {
				t.Fatal("approval granted by selection")
			}
			if !want {
				return
			}
			later := e.tracker.Begin("就按这个算。", false)
			e.commitTurn(later)
			_, out = e.prepareQuoteRevision(later, revisionCall(confirmationArgs(rev.ID, "confirm")))
			if out != "" || e.tools.confirmedRevision != rev.ID {
				t.Fatal("later approval failed", out)
			}
			if len(e.obligations.stack) != 1 || e.obligations.next().checkpoint.ItemID != "other" {
				t.Fatal("obsolete selection returned after approval")
			}
		})
	}
}
