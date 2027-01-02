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
		{"没有其他调整了，麻烦重新报个总价。", true},
		{"其他都不变。", true},
		{"你报吧。", true},
		{"那请您直接报个总价吧。", true},
		{"请再帮我算一下吧。", true},
		{"你报吧，车损险含划痕吗？", false},
		{"先别报吧。", false},
		{"算了吧。", false},
		{"你报吧？", false},
		{"没有，就这个。", true},
		{"没有，就这个，免赔额怎么理解？", false},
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
	p.turn.Transcript = "你报吧。"
	if e.runningQuoteReply(p) != "" {
		t.Fatal("unconfirmed imperative treated as a confirmed calculation")
	}
	task.Request.Arguments = []byte("{}")
	for _, q := range []string{"那就先按认方案报个总价吧。", "我说多少钱？", "好的，先按默认方案报个总价吧。", "那先按默认方案。", "先按默认方案报个总价吧。", "我确认一下，你先按默认方案给我报个总价吧。"} {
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

func TestPlayedQuoteDoesNotResumeAnInterruptedAcknowledgment(t *testing.T) {
	for _, tc := range []struct {
		input    string
		complete bool
		resume   bool
	}{
		{"没有其他调整。", true, false},
		{"好的，那就不改了。", true, false},
		{"没有其他调整。", false, true},
		{"没有其他调整，重新报个总价。", true, true},
		{"没有其他调整，车损保什么？", true, true},
		{"没有其他调整吗？", true, true},
	} {
		e, task, _, turn := coalescedQuote(t)
		e.opts.Cfg.Duplex.InterruptionRecovery = true
		delete(e.tools.tasks, task.ID)
		e.tools.lastResult = task
		e.tools.lastResultComplete = tc.complete
		turn.Transcript = tc.input
		turn.AppendResponse("好嘞，那就按这个方案。")
		if got := e.interruptionSnapshot() != nil; got != tc.resume {
			t.Errorf("%q played=%t: got resume=%t", tc.input, tc.complete, got)
		}
	}
}

func TestSynthesisOriginDoesNotMoveMetrics(t *testing.T) {
	now := time.Now()
	child := &Turn{continuationOrigin: taskOrigin{turnID: "a", speechEndAt: now, endSilenceMS: 380}}
	if !child.synthesisOrigin().Equal(now.Add(-380*time.Millisecond)) || !child.Timings().SpeechEndAt.IsZero() {
		t.Fatal("missing continuation deadline or changed latency origin")
	}
	child.QuoteResult = true
	if !child.synthesisOrigin().IsZero() {
		t.Fatal("quote callback inherited caller deadline")
	}
	child.QuoteResult = false
	child.MarkSpeechEnd(now, 0, 180)
	if !child.synthesisOrigin().Equal(now.Add(-180 * time.Millisecond)) {
		t.Fatal("parent overrode newest caller")
	}
	if !(&Turn{}).synthesisOrigin().IsZero() {
		t.Fatal("unconfirmed speculation got an origin")
	}
}
