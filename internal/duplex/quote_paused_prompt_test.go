package duplex

import (
	"testing"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider"
)

func TestPausedQuoteProposalReadback(t *testing.T) {
	for _, tc := range []struct {
		text, args, want string
		breakdown        bool
	}{
		{"三者险如果改成三百万。", `{"config":{"三者险":"300万"}}`, "您想看看三者险改成300万的方案，还有其他保障要调整吗？", true},
		{"那四百万的也帮我算一下，其他都不变。", `{"configs":[{"三者险":"400万"}]}`, "您想再看三者险400万的方案，还有其他保障要调整吗？", false},
	} {
		t.Run(tc.text, func(t *testing.T) {
			e, first := interruptedPlan(t)
			e.tools.quoteBrief = comparisonChoiceEngine().tools.quoteBrief
			e.tools.lastResultTurn = first.ID
			e.requestedLiability.hear("三者险如果改成三百万。", e.liabilityOptions())
			e.requestedLiability.hear(tc.text, e.liabilityOptions())
			p := stagePromptTest(t, e, tc.text, tc.args)
			rev, d := e.tools.quoteRevision, first.quoteDelivery
			if d.status != "paused" || rev.ResumeBreakdown != tc.breakdown {
				t.Fatalf("wrong stage %q breakdown=%v", d.status, rev.ResumeBreakdown)
			}
			before, v := e.memorySnapshot()
			p.turn.interruption = &live.InterruptionContext{ItemID: first.ID, Request: "给我报个价。"}
			if got := e.quotePromptReply(p); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
			if after, w := e.memorySnapshot(); v != w || string(before) != string(after) || e.tools.quoteRevision != rev || e.tools.confirmedRevision != "" || d.status != "paused" || rev.ResumeBreakdown != tc.breakdown {
				t.Fatal("readback changed the paused quote or confirmed an edit")
			}
			for _, id := range []string{"", "other"} {
				p.turn.interruption.ItemID = id
				if got := e.quotePromptReply(p); got != "" {
					t.Fatalf("consumed another interruption: %q", got)
				}
			}
			p.turn.interruption.ItemID = first.ID
			p.turn.Transcript = tc.text + "免赔额是什么意思？"
			if got := e.quotePromptReply(p); got != "" {
				t.Fatalf("mixed proposal: %q", got)
			}
			p.turn.Transcript = tc.text
			d.status = "superseded"
			if got := e.quotePromptReply(p); got != "" {
				t.Fatalf("stale delivery: %q", got)
			}
			d.status = "paused"
			e.tools.lastResultTurn = "newer"
			if got := e.quotePromptReply(p); got != "" {
				t.Fatalf("replaced owner: %q", got)
			}
			e.tools.lastResultTurn = first.ID
			confirm := &Turn{ID: "confirm", Transcript: "其他都不变，按这个算。"}
			if _, reply := e.prepareQuoteRevision(confirm, revisionCall(confirmationArgs(rev.ID, "confirm"))); reply != "" {
				t.Fatal(reply)
			}
			e.tools.bindRevisedBreakdown(rev, "replacement", confirm)
			if e.tools.readoutScope.revisedBreakdown != tc.breakdown {
				t.Fatal("incorrect coverage recovery after confirmation")
			}
		})
	}
}

func TestPausedQuoteProposalSkipsSyntheticWait(t *testing.T) {
	const proposal = "那四百万的也帮我算一下，其他都不变。"
	const variant = `{"configs":[{"三者险":"400万"}]}`
	for _, tc := range []struct {
		name, text, args string
		wait             bool
	}{
		{"variant", proposal, variant, false},
		{"conditional", "三者险如果改成三百万。", `{"config":{"三者险":"300万"}}`, false},
		{"question", proposal + "免赔额是什么意思？", variant, true},
		{"answer", proposal, `{"configs":[{"三者险":"400万"}],"_golive_waiting_answer":"免赔额是您自己承担的部分。"}`, true},
		{"unrelated", proposal, variant, true},
		{"queued", proposal, variant, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _, _, pending := newAckHandoffTest(t)
			old, first := interruptedPlan(t)
			e.tools = old.tools
			e.opts.Cfg.Duplex.QuoteInterruptionRecovery = true
			e.tools.quoteBrief = comparisonChoiceEngine().tools.quoteBrief
			e.tools.lastResultTurn = first.ID
			e.requestedLiability.hear("三者险如果改成三百万。", e.liabilityOptions())
			e.requestedLiability.hear(tc.text, e.liabilityOptions())
			turn := pending.turn
			turn.Transcript = tc.text
			turn.interruption = &live.InterruptionContext{ItemID: first.ID, Request: "给我报个价。"}
			if tc.name == "unrelated" {
				turn.interruption.ItemID = "another"
			}
			if tc.name == "queued" {
				e.waitingAnswer = &toolWaitingAnswer{caller: turn}
			}
			// Hold the floor to inspect the scheduler before it starts the next turn.
			e.userOpen = true
			call := revisionCall(tc.args)
			call.ID = "stage"
			e.onServerCalls(backendJob{turn: turn}, []provider.ToolCall{call})
			if len(e.continuations) != 1 || e.tools.quoteRevision == nil || e.tools.confirmedRevision != "" || first.quoteDelivery.status != "paused" {
				t.Fatalf("expected staged proposal with one continuation, got %+v", e.continuations)
			}
			if got := e.hasWaitingAnswer(); got != tc.wait {
				t.Fatalf("waiting answer = %t, want %t", got, tc.wait)
			}
			if !tc.wait {
				e.userOpen = false
				e.drainDeferred()
				next := e.tracker.Current()
				if next == turn || next.waitingAnswerFor != nil || next.quotePrompt == "" || len(e.continuations) != 0 {
					t.Fatal("expected confirmation as the very next turn")
				}
			}
		})
	}
}
