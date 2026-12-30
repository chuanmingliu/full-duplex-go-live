package duplex

import (
	"strings"
	"testing"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider"
)

func TestSplitEditCutDuringReadback(t *testing.T) {
	const request = "三项都按共享保额加上。"
	const cut = "好的，三者、"
	const full = "好的，三项医保外用药都按共享保额加上，"
	const confirm = "还有其他保障要调整吗？"
	const acknowledgment = "好的，三项都按共享保额加上，我给您重新算一下总价。"
	const readback = "三者、司机和乘客的医保外用药都按共享保额。还有其他保障要调整吗？"
	for _, tc := range []struct {
		name, edit, segment, spoken, args, want string
		retired                                 bool
	}{
		{"cut equivalent wording", request, full, "", splitSharedArgs, readback, true},
		{"completed opener", request, "三项医保外用药都按共享保额加上，", "", splitSharedArgs, readback, true},
		{"played equivalent", request, full, full, splitSharedArgs, confirm, true},
		{"played standard", request, full, "三者、司机和乘客的医保外用药都按共享保额。", splitSharedArgs, confirm, true},
		{"played echo", request, full, acknowledgment, splitSharedArgs, confirm, true},
		{"unplayed equivalent", request, full, full, splitSharedArgs, readback, true},
		{"truncated echo", request, full, full, splitSharedArgs, readback, true},
		{"wrong scope", request, "好的，两项医保外用药都按共享保额加上，", "", splitSharedArgs, "", false},
		{"mixed echo", request, full, "好的，三项医保外用药都按共享保额加上，另外保额是多少？", splitSharedArgs, "", true},
		{"wrong amount", request, "好的，三项医保外用药都按十万加上，", "", splitSharedArgs, "", false},
		{"fresh stage", request, cut, "", splitSharedArgs, readback, true},
		{"matching acknowledgment", request, cut, acknowledgment, splitSharedArgs, readback, true},
		{"still speaking", request, cut, "好的，三项都按共享保额加上，", splitSharedArgs, readback, true},
		{"independent question", request + "解释一下免赔额。", cut, acknowledgment, splitSharedArgs, "", false},
		{"unrelated interruption", request, "刚才说的", acknowledgment, splitSharedArgs, "", false},
		{"wrong stage", request, cut, acknowledgment, `{"config":{"医保外用药责任险-三者":"共享保额"}}`, "", false},
		{"unrelated response", request, cut, "免赔额是自担部分。", splitSharedArgs, "", true},
		{"different coverage", "乘客责任险改成十万。", "嗯，乘客责任险，", "", `{"config":{"乘客责任险":"10万"}}`, "乘客责任险按10万，还有其他保障要调整吗？", true},
		{"contradicting tier", "乘客责任险改成十万。", "嗯，乘客责任险按5万，", "", `{"config":{"乘客责任险":"10万"}}`, "", false},
		{"changed checkpoint", request, cut, acknowledgment, splitSharedArgs, "", false},
		{"unrelated queued question", request, cut, acknowledgment, splitSharedArgs, "", true},
		{"stale receipt", request, cut, acknowledgment, splitSharedArgs, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, p := newLateContinuationTest(t)
			e.tools = comparisonChoiceEngine().tools
			options := e.quoteSchema().Options
			options[driverMedical], options[passengerMedical] = []string{"共享保额"}, []string{"共享保额"}
			options["乘客责任险"] = []string{"5万", "10万"}
			p.turn = e.tracker.Begin("然后重新报个总价。", false)
			e.commitTurn(p.turn)
			cp := &live.InterruptionContext{ItemID: "item_36", Revision: 1, Request: tc.edit, Segment: tc.segment}
			p.turn.interruption, p.turn.separateRecovery = cp, true
			if tc.name == "unrelated queued question" {
				e.enqueueSpeech(live.InterruptionContext{ItemID: "other", Request: "杯盖为什么能保温？"})
			}
			if tc.name == "completed opener" {
				cp.Completed = "好的，"
			}
			e.enqueueSpeech(*cp)
			if tc.name == "changed checkpoint" {
				cp.Segment = "三者、"
			}
			p.turn.AppendResponse(tc.spoken)
			if strings.HasPrefix(tc.name, "played ") {
				p.turn.SetSpoken(tc.spoken)
				p.turn.markCompletedNaturally()
			}
			if tc.name == "truncated echo" {
				p.turn.SetSpoken(tc.spoken)
				p.turn.MarkCompleted()
			}
			call := revisionCall(tc.args)
			call.ID = "stage"
			p.calls = []provider.ToolCall{call}
			before, v := e.memorySnapshot()
			_, out := e.prepareQuoteRevision(p.turn, call)
			if !strings.Contains(out, quoteRevisionSaved) {
				t.Fatal(out)
			}
			if tc.name == "stale receipt" {
				out = revisionReply("awaiting_confirmation", clarifyQuoteReply, e.tools.quoteRevision)
			}
			p.outputs = map[string]string{call.ID: out}
			e.retireCoveredEdit(p)
			if tc.name == "unrelated queued question" {
				if len(e.obligations.stack) != 1 || e.obligations.stack[0].checkpoint.ItemID != "other" {
					t.Fatal("must preserve only the independent question")
				}
			} else if e.obligations.pending() == tc.retired {
				t.Fatalf("pending=%v want retired=%v", e.obligations.pending(), tc.retired)
			}
			if got := e.quotePromptReply(p); got != tc.want {
				t.Fatalf("prompt=%q want %q", got, tc.want)
			}
			if after, w := e.memorySnapshot(); string(before) != string(after) || v != w || e.tools.quoteRevision == nil || e.tools.confirmedRevision != "" || len(e.tools.tasks) != 0 {
				t.Fatal("changed or submitted the quote")
			}
		})
	}
}

func TestExtraLimitPairASRPauses(t *testing.T) {
	for _, tc := range []struct {
		text  string
		match bool
	}{
		{"那四百万的也帮我，算一下，其他都不变。", true},
		{"那四百万的也帮我, 算一下，其他都不变。", true},
		{"那四百万的也帮我 算一下，其他都不变。", true},
		{"那四百万的也帮我，别算了。", false},
		{"那四百万的也帮我，算一下，免赔额是什么？", false},
		{"那四百万的也帮我？算一下，其他都不变。", false},
		{"那四，百万的也帮我，算一下，其他都不变。", false},
	} {
		t.Run(tc.text, func(t *testing.T) {
			for _, variant := range []struct{ args, prefix string }{
				{`{"configs":[{"三者险":"400万"}]}`, "您想再看三者险400万的方案，"},
				{twoLimitArgs, "三者险对比300万和400万两档，"},
			} {
				e := comparisonChoiceEngine()
				e.tools.memory.Patch([]byte(`{"quote":{"三者险":"300万"}}`))
				e.requestedLiability.hear("三者险按300万。", e.liabilityOptions())
				e.requestedLiability.hear(tc.text, e.liabilityOptions())
				p := stagePromptTest(t, e, tc.text, variant.args)
				want := ""
				if tc.match {
					want = variant.prefix + "还有其他保障要调整吗？"
				}
				if got := e.quotePromptReply(p); got != want {
					t.Fatalf("got %q want %q", got, want)
				}
			}
		})
	}
}
