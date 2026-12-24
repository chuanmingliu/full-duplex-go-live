package duplex

import (
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/chuanmingliu/golive/internal/tools"
)

func TestRunningQuoteReplyUsesCurrentTaskOnly(t *testing.T) {
	e := confirmationEngine()
	_, ver := e.memorySnapshot()
	ts := e.tools
	task := &tools.Task{ID: "active", Tool: ts.byName["quote_total"], Request: tools.Request{MemoryVersion: ver, Arguments: []byte(`{"config":{"三者险":"300万"}}`)}}
	ts.tasks = map[string]*tools.Task{"active": task}
	ts.quoteTaskID = task.ID
	ts.origins = map[string]taskOrigin{"active": {turnID: "caller"}}
	p := &pendingResponse{turn: &Turn{ID: "caller"}, generatedAck: true, scriptedTask: "active", calls: []provider.ToolCall{revisionCall(confirmationArgs("revision-1", "confirm"))}}
	for _, tc := range []struct {
		input string
		want  bool
	}{
		{"没有其他调整，重新报个总价吧。", true},
		{"没有其他调整，就按三百万重新报总价。", true},
		{"其他都不变。", true},
		{"确认吗？", false},
		{"没有其他调整，保额是什么意思？", false},
		{"那先别算了。", false},
		{"先按默认方案帮我报个总价吧，我说怎么购买。", true},
	} {
		p.turn.Transcript = tc.input
		if got := e.runningQuoteReply(p); (got != "") != tc.want || (tc.want && e.quoteAckGrace(p) != 80*time.Millisecond) {
			t.Errorf("%s got %q", tc.input, got)
		}
	}
	if e.runningQuoteReply(p) != checkoutSteps {
		t.Fatal("missed independent purchase question")
	}
	p.turn.Transcript = "没有其他调整。"
	p.scripted = "configured"
	if e.quoteAckGrace(p) != ackGrace || e.runningQuoteReply(p) != "" {
		t.Fatal("changed fixed acknowledgment")
	}
	p.scripted = ""
	ts.quoteRevisionSerial++
	if e.runningQuoteReply(p) != "" {
		t.Fatal("stale revision")
	}
	ts.quoteRevisionSerial--
	ts.lastResult = nil
	p.calls[0] = revisionCall("{}")
	task.Request.Arguments = []byte("{}")
	for _, q := range []string{"我说多少钱？", "先按默认方案报个总价吧。", "我确认一下，你先按默认方案给我报个总价吧。"} {
		p.turn.Transcript = q
		if e.runningQuoteReply(p) == "" || e.quoteAckGrace(p) >= ackGrace {
			t.Errorf("missed price-only task: %s", q)
		}
	}
	p.turn.Transcript = "报价，另外保额是什么意思？"
	if e.runningQuoteReply(p) != "" {
		t.Fatal("lost an independent explanation")
	}
	p.turn.Transcript = "我说多少钱？"
	delete(ts.tasks, task.ID)
	if e.runningQuoteReply(p) != "" {
		t.Fatal("waiting speech after completion")
	}
}
