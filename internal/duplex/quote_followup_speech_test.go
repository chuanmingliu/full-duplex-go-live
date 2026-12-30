package duplex

import (
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/chuanmingliu/golive/internal/tools"
)

func TestAdditionalQuoteVariantReadback(t *testing.T) {
	const request = "那四百万的也帮我算一下，其他都不变。"
	const variant = `{"configs":[{"三者险":"400万"}]}`
	for _, tc := range []struct {
		text, args, want string
	}{
		{request, variant, "您想再看三者险400万的方案，还有其他保障要调整吗？"},
		{"那100万的也算一下。", `{"configs":[{"三者险":"100万"}]}`, "您想再看三者险100万的方案，还有其他保障要调整吗？"},
		{request, `{"configs":[{"三者险":"300万"}]}`, ""},
		{request, `{"configs":[{"三者险":"400万","车损险":false}]}`, ""},
		{request, `{"config":{"三者险":"400万"}}`, ""},
		{"那四百万的也算一下，保额是什么意思？", variant, ""},
		{"那四百万的也算一下？", variant, ""},
		{"那三四百万的也算一下。", variant, ""},
		{"那3四百万的也算一下。", variant, ""},
		{"那四百万的先别算了。", variant, ""},
		{"那四百万的也算一下，司机险不保。", variant, ""},
	} {
		e := comparisonChoiceEngine()
		e.requestedLiability.hear("三者险如果改成三百万。", e.liabilityOptions())
		e.requestedLiability.hear(tc.text, e.liabilityOptions())
		before, ver := e.memorySnapshot()
		p := stagePromptTest(t, e, tc.text, tc.args)
		if got := e.quotePromptReply(p); got != tc.want {
			t.Errorf("%s %s got %q, want %q", tc.text, tc.args, got, tc.want)
		}
		if after, v := e.memorySnapshot(); string(after) != string(before) || v != ver || e.tools.quoteRevision == nil || e.tools.confirmedRevision != "" {
			t.Fatal("readback prematurely committed the quote")
		}
		p.turn.interruption = &live.InterruptionContext{Request: "解释保额"}
		if got := e.quotePromptReply(p); got != "" {
			t.Fatalf("skipped interruption: %q", got)
		}
	}
	e := comparisonChoiceEngine()
	e.requestedLiability.hear("三者险按三百万。", e.liabilityOptions())
	e.requestedLiability.hear("医保外用药呢？", e.liabilityOptions())
	e.requestedLiability.hear(request, e.liabilityOptions())
	if got := e.quotePromptReply(stagePromptTest(t, e, request, variant)); got != "" {
		t.Fatal("displaced coverage:", got)
	}
}

func TestConfirmedRepriceSpeech(t *testing.T) {
	e := confirmationEngine()
	p := stagePromptTest(t, e, "把三者险改成三百万。", `{"config":{"三者险":"300万"}}`)
	ts := e.tools
	const request = "然后重新报个总价。"
	if got := e.runningQuoteReply(p); got != "" {
		t.Fatal("unconfirmed draft:", got)
	}
	turn := &Turn{ID: "later", Transcript: request}
	call := revisionCall(confirmationArgs(ts.quoteRevision.ID, "confirm"))
	submitted, out := e.prepareQuoteRevision(turn, call)
	if out != "" || ts.quoteRevision != nil {
		t.Fatal("no confirmed submission:", out)
	}
	_, version := e.memorySnapshot()
	task := &tools.Task{ID: "q", Tool: ts.byName["quote_total"], Request: tools.Request{MemoryVersion: version, Arguments: []byte(submitted.Arguments)}}
	ts.quoteTaskID, ts.quoteTaskRevision = task.ID, ts.quoteRevisionSerial
	ts.tasks = map[string]*tools.Task{task.ID: task}
	ts.origins = map[string]taskOrigin{task.ID: {turnID: turn.ID}}
	p = &pendingResponse{turn: turn, calls: []provider.ToolCall{call}, generatedAck: true, scriptedTask: task.ID}
	for _, tc := range []struct {
		text  string
		short bool
	}{
		{request, true}, {"重新算一下总保费吧。", true}, {"就这个。", true},
		{"就这个？", false}, {"就这个，保额是什么？", false},
		{"然后重新报个总价，免赔额是什么意思？", false},
		{"重新报个总价？", false}, {"先等等，别报总价。", false},
		{"改成另一档再重新报个价。", false},
	} {
		turn.Transcript = tc.text
		want := ackGrace
		if tc.short {
			want = 80 * time.Millisecond
		}
		if got := e.runningQuoteReply(p); (got != "") != tc.short || e.quoteAckGrace(p) != want {
			t.Errorf("%q got %q grace=%v", tc.text, got, e.quoteAckGrace(p))
		}
	}
	task.Request.Arguments = []byte(`{"configs":[{"三者险":"300万"}]}`)
	turn.Transcript = "没有。"
	if got := e.runningQuoteReply(p); got != "我在核算这个方案的保费。" || e.quoteAckGrace(p) != 80*time.Millisecond {
		t.Fatalf("incorrect hypothetical status: %q", got)
	}
	turn.Transcript = request
	turn.interruption = &live.InterruptionContext{Request: "解释保额"}
	if e.quoteAckGrace(p) != ackGrace {
		t.Fatal("shortened while interrupted")
	}
	turn.interruption = nil
	p.calls[0] = revisionCall("{}")
	if e.quoteAckGrace(p) != ackGrace {
		t.Fatal("used an unconfirmed quote")
	}
	p.calls[0] = call
	delete(ts.tasks, task.ID)
	if e.runningQuoteReply(p) != "" {
		t.Fatal("status after completion")
	}
}

func TestConditionalLimitReadbackPreservesStage(t *testing.T) {
	for _, tc := range []struct{ request, want string }{
		{"三者险如果改成三百万。", "您想看看三者险改成300万的方案，还有其他保障要调整吗？"},
		{"那如果三者险改成300万呢？", ""},
		{"三者险如果改成三百万，差多少？", ""},
		{"三者险如果改成两百万。", ""},
		{"三者险如果改成两三百万。", ""},
		{"三者险如果改成2三百万。", ""},
		{"三者险如果改成三百万，车损险呢？", ""},
	} {
		e := comparisonChoiceEngine()
		p := stagePromptTest(t, e, tc.request, `{"config":{"三者险":"300万"}}`)
		if got := e.quotePromptReply(p); got != tc.want || e.tools.quoteRevision == nil || e.tools.confirmedRevision != "" {
			t.Errorf("%q got %q, want %q with pending revision", tc.request, got, tc.want)
		}
	}
}
