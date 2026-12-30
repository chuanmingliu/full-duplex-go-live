package duplex

import (
	"testing"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/chuanmingliu/golive/internal/tools"
)

func TestExtraLimitPairReadback(t *testing.T) {
	const ask = "那四百万的也帮我算一下，其他都不变。"
	const reply = "三者险对比300万和400万两档，还有其他保障要调整吗？"
	for _, tc := range []struct{ name, prior, text, args, want string }{
		{"staged pair", "300万", ask, twoLimitArgs, reply},
		{"reverse", "300万", ask, `{"configs":[{"三者险":"400万"},{"三者险":"300万"}]}`, reply},
		{"other tiers", "100万", "那两百万也算一下。", `{"configs":[{"三者险":"200万"},{"三者险":"100万"}]}`, "三者险对比100万和200万两档，还有其他保障要调整吗？"},
		{"unknown base", "", ask, twoLimitArgs, ""},
		{"different base", "200万", ask, twoLimitArgs, ""},
		{"same as base", "400万", ask, twoLimitArgs, ""},
		{"unasked tier", "300万", "那两百万也算一下。", twoLimitArgs, ""},
		{"duplicate", "300万", ask, `{"configs":[{"三者险":"400万"},{"三者险":"400万"}]}`, ""},
		{"extra coverage", "300万", ask, `{"configs":[{"三者险":"300万","车损险":true},{"三者险":"400万"}]}`, ""},
		{"question", "300万", "那四百万的也帮我算一下，免赔额是什么？", twoLimitArgs, ""},
		{"correction", "300万", "那四百万的别算了。", twoLimitArgs, ""},
		{"displaced", "300万", ask, twoLimitArgs, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := comparisonChoiceEngine()
			e.tools.memory = tools.NewMemory(map[string]any{"quote": map[string]any{"三者险": tc.prior}})
			e.requestedLiability.hear("三者险按"+tc.prior+"。", e.liabilityOptions())
			if tc.name == "displaced" {
				e.requestedLiability.hear("司机险呢？", e.liabilityOptions())
			}
			e.requestedLiability.hear(tc.text, e.liabilityOptions())
			before, v := e.memorySnapshot()
			p := stagePromptTest(t, e, tc.text, tc.args)
			if got := e.quotePromptReply(p); got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
			if after, w := e.memorySnapshot(); v != w || string(before) != string(after) || e.tools.confirmedRevision != "" || e.tools.quoteRevision == nil || len(e.tools.tasks) > 0 {
				t.Fatal("confirmation changed the selection or submitted pricing")
			}
			p.outputs[p.calls[0].ID] = revisionReply("awaiting_confirmation", "clarify", e.tools.quoteRevision)
			if got := e.quotePromptReply(p); got != "" {
				t.Fatalf("incorrect receipt: %q", got)
			}
		})
	}
}

func TestExtraLimitPairInterruptedOwner(t *testing.T) {
	e, first := interruptedPlan(t)
	e.tools.quoteBrief = comparisonChoiceEngine().tools.quoteBrief
	e.tools.lastResultTurn = first.ID
	e.requestedLiability.hear("三者险两百万。", e.liabilityOptions())
	text := "那三百万也算一下。"
	e.requestedLiability.hear(text, e.liabilityOptions())
	p := stagePromptTest(t, e, text, `{"configs":[{"三者险":"300万"},{"三者险":"200万"}]}`)
	p.turn.interruption = &live.InterruptionContext{ItemID: first.ID, Request: "给我报价。"}
	if got := e.quotePromptReply(p); got != "三者险对比200万和300万两档，还有其他保障要调整吗？" {
		t.Fatalf("missing paused confirmation %q", got)
	}
	p.turn.interruption.ItemID = "unrelated"
	if got := e.quotePromptReply(p); got != "" {
		t.Fatalf("lost unrelated interruption %q", got)
	}
}

func TestAlreadyConfirmedComparisonSpeech(t *testing.T) {
	const con = "两档保费都在核算。"
	for _, name := range []string{"valid", "no running task", "stale", "not matching", "other question", "queued explanation", "different selection", "not confirmed", "canceled", "prior has spoken", "missing receipt", "one alternative", "one unknown", "one mixed", "one question", "one stale", "unknown variant", "other task", "wrong request", "wrong action"} {
		t.Run(name, func(t *testing.T) {
			e := comparisonChoiceEngine()
			ts := e.tools
			_ = stagePromptTest(t, e, "对比三者险三百万和四百万。", twoLimitArgs)
			confirm := revisionCall(confirmationArgs(ts.quoteRevision.ID, "confirm"))
			confirm.ID = "confirmation"
			submission, out := e.prepareQuoteRevision(&Turn{ID: "original", Transcript: "没有。"}, confirm)
			if out != "" {
				t.Fatal(out)
			}
			before, v := e.memorySnapshot()
			task := &tools.Task{ID: "running", Tool: ts.byName["quote_total"], Request: tools.Request{MemoryVersion: v, Memory: before, Arguments: []byte(submission.Arguments), QuotePlanVersion: e.quotePlanVersion("quote_total")}}
			ts.tasks = map[string]*tools.Task{task.ID: task}
			ts.latest = map[string]string{"quote_total": task.ID}
			ts.quoteTaskID, ts.quoteTaskRevision = task.ID, ts.quoteRevisionSerial
			ts.origins = map[string]taskOrigin{task.ID: {turnID: "original"}}
			turn := &Turn{ID: "tail", Transcript: "就这个。"}
			confirm.ID = "repeat"
			_, out = e.prepareQuoteRevision(turn, confirm)
			p := &pendingResponse{server: true, turn: turn, calls: []provider.ToolCall{confirm}, outputs: map[string]string{confirm.ID: out}}
			want := ""
			switch name {
			case "valid":
				want = con
			case "no running task":
				delete(ts.tasks, task.ID)
			case "stale":
				ts.quoteRevisionSerial++
			case "not matching":
				p.calls[0].Arguments = confirmationArgs("wrong", "confirm")
			case "other question":
				turn.Transcript = "就这个，保额是什么意思？"
			case "queued explanation":
				e.enqueueSpeech(live.InterruptionContext{ItemID: "older", Request: "杯盖呢？"})
			case "different selection":
				ts.memory.Patch([]byte(`{"quote":{"三者险":"100万"}}`))
			case "not confirmed":
				ts.confirmedRevision = ""
			case "canceled":
				task.Cancel()
			case "prior has spoken":
				turn.AppendResponse("在算了。")
			case "missing receipt":
				p.outputs = nil
			case "one alternative", "one unknown", "one mixed", "one question", "one stale":
				task.Request.Arguments = []byte(`{"configs":[{"三者险":"400万"}]}`)
				switch name {
				case "one alternative":
					want = "我在核算这个方案的保费。"
				case "one unknown":
					task.Request.Arguments = []byte(`{"configs":[{"三者险":"999万"}]}`)
				case "one mixed":
					task.Request.Arguments = []byte(`{"configs":[{"三者险":"400万","车损险":true}]}`)
				case "one question":
					turn.Transcript = "就这个，免赔额呢？"
				case "one stale":
					ts.quoteRevisionSerial++
				}
			case "unknown variant":
				task.Request.Arguments = []byte(`{"configs":[{"三者险":"300万"},{"三者险":"999万"}]}`)
			case "other task":
				ts.latest["quote_total"] = "newer"
			case "wrong request":
				turn.Transcript = "改成这个。"
			case "wrong action":
				p.calls[0].Arguments = confirmationArgs(ts.confirmedRevision, "cancel")
			}
			if got := e.quotePromptReply(p); got != want {
				t.Fatalf("got %q want %q; receipt %s", got, want, out)
			}
		})
	}
}
