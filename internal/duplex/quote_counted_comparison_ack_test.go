package duplex

import (
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/chuanmingliu/golive/internal/tools"
)

func TestCountedComparisonAck(t *testing.T) {
	const text = "没有其他调整，就这三个保额比一下。"
	const reply = "我在分别核算这几档的保费。"
	for _, tc := range []struct {
		name, input string
		accept      bool
	}{
		{"base plus alternatives", text, true},
		{"fragment before named count", "别的改动，就按这三档对比一下。", true},
		{"fragment before explicit count", "其他调整，就这三个保额比一下。", true},
		{"possible addition", "有其他调整，就这三个保额比一下。", false},
		{"uncertain scope", "其他调整，这三个保额比一下。", false},
		{"numeral", "请帮我把这3档对比一下。", true},
		{"four distinct", "其他都不变，这四个保额比较一下吧。", true},
		{"base included once", "就这两档比一下。", true},
		{"overcount", "就这四个保额比一下。", false},
		{"undercount", "就这两个保额比一下。", false},
		{"question", "就这三个保额比一下？", false},
		{"question side clause", "就这三个保额比一下，免赔额是什么？", false},
		{"change", "加上车损险，就这三个保额比一下。", false},
		{"other scope", "司机这三个保额比一下。", false},
		{"cancel", "先别把这三个保额比一下。", false},
		{"asr prefix", text, false},
		{"nonmatching revision", text, false},
		{"stale", text, false},
		{"mixed variant", text, false},
		{"repeated variant", text, false},
		{"unavailable tier", text, false},
		{"no base", text, false},
		{"single revision", text, false},
		{"extra args", text, false},
		{"other task", text, false},
		{"unsettled base", text, false},
		{"unanswered", text, false},
		{"current submission with recovery", text, true},
		{"current submission with new question", "这三个保额比一下，免赔额是什么？", false},
		{"no receipt", text, false},
		{"different call", text, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := comparisonChoiceEngine()
			ts := e.tools
			_ = stagePromptTest(t, e, "对比三者险三百万和四百万。", twoLimitArgs)
			origin := &Turn{ID: "confirmed", Transcript: text}
			confirm := revisionCall(confirmationArgs(ts.quoteRevision.ID, "confirm"))
			confirm.ID = "compare"
			submission, out := e.prepareQuoteRevision(origin, confirm)
			if out != "" {
				t.Fatal(out)
			}
			mem, ver := e.memorySnapshot()
			task := &tools.Task{ID: "active", Tool: ts.byName["quote_total"], Request: tools.Request{CallID: confirm.ID, Memory: mem, MemoryVersion: ver, Arguments: []byte(submission.Arguments), QuotePlanVersion: e.quotePlanVersion("quote_total")}}
			ts.tasks = map[string]*tools.Task{task.ID: task}
			ts.latest = map[string]string{"quote_total": task.ID}
			ts.quoteTaskID, ts.quoteTaskRevision = task.ID, ts.quoteRevisionSerial
			ts.origins = map[string]taskOrigin{task.ID: {turnID: origin.ID}}
			origin.Transcript = tc.input
			p := &pendingResponse{server: true, generatedAck: true, scriptedTask: task.ID, turn: origin, calls: []provider.ToolCall{confirm}}
			switch tc.name {
			case "four distinct":
				task.Request.Arguments = []byte(`{"configs":[{"三者险":"100万"},{"三者险":"300万"},{"三者险":"400万"}]}`)
			case "base included once":
				task.Request.Arguments = []byte(`{"configs":[{"三者险":"200万"},{"三者险":"400万"}]}`)
			case "asr prefix":
				origin.questionPrefix = "另外，"
			case "nonmatching revision":
				p.calls[0].Arguments = confirmationArgs("old", "confirm")
			case "stale":
				ts.quoteRevisionSerial++
			case "mixed variant":
				task.Request.Arguments = []byte(`{"configs":[{"三者险":"300万","车损险":false},{"三者险":"400万"}]}`)
			case "repeated variant":
				task.Request.Arguments = []byte(`{"configs":[{"三者险":"300万"},{"三者险":"300万"}]}`)
			case "unavailable tier":
				task.Request.Arguments = []byte(`{"configs":[{"三者险":"300万"},{"三者险":"999万"}]}`)
			case "no base":
				task.Request.Memory = nil
			case "single revision":
				ts.quoteTaskSingleRevision = true
			case "extra args":
				task.Request.Arguments = []byte(`{"configs":[{"三者险":"300万"},{"三者险":"400万"}],"compare_coverage":"车损险"}`)
			case "other task":
				ts.latest["quote_total"] = "newer"
			case "unsettled base":
				task.Request.QuoteBaseDefault = true
			case "current submission with recovery", "current submission with new question":
				e.tracker = NewTracker(&e.gen)
				turn := e.tracker.Begin(tc.input, false)
				turn.commit(func(any) {})
				ts.origins[task.ID] = taskOrigin{turnID: turn.ID}
				p.turn, p.asyncSubmitted = turn, true
				turn.separateRecovery = true
				turn.interruption = &live.InterruptionContext{ItemID: "prior", Request: "杯盖呢？"}
				e.enqueueSpeech(*turn.interruption)
			case "unanswered":
				e.enqueueSpeech(live.InterruptionContext{ItemID: "old", Request: "杯盖呢？"})
			case "different call":
				task.Request.CallID = "unrelated"
			case "no receipt":
				ts.confirmedRevision = ""
			}
			want, wait := "", ackGrace
			if tc.accept {
				want, wait = reply, 80*time.Millisecond
			}
			if got := e.runningQuoteReply(p); got != want || e.quoteAckGrace(p) != wait {
				t.Fatalf("reply=%q grace=%v, want %q %v", got, e.quoteAckGrace(p), want, wait)
			}
			delete(ts.tasks, task.ID)
			if e.runningQuoteReply(p) != "" || e.quoteAckGrace(p) != ackGrace {
				t.Fatal("ready result must win")
			}
		})
	}
}
