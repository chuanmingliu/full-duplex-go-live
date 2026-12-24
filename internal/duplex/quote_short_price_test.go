package duplex

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/chuanmingliu/golive/internal/tools"
)

var shortPricePlans = map[string]string{
	"revision":   `{"config":{"三者险":"400万"}}`,
	"preview":    `{"configs":[{"三者险":"400万"}]}`,
	"comparison": `{"configs":[{"三者险":"300万"},{"三者险":"400万"}]}`,
}

func TestShortPriceRequestCannotInventTotal(t *testing.T) {
	for name, args := range shortPricePlans {
		t.Run(name, func(t *testing.T) {
			opts := quoteConfig()
			c := newCollector(opts.Cfg.ClientRate)
			q := &blockedRevisionQuote{requests: make(chan tools.Request, 4)}
			e := startQuoteEngine(t, opts, Deps{ASR: newTrailingASR(""), LLM: &oneDeltaLLM{text: "三者险四百万，整单一共10901元。"}, Emit: c.emit}, q)
			e.SeedMemory(map[string]any{"quote": map[string]any{"三者险": "300万", "车损险": true}})
			e.post(func() {
				call := revisionCall(args)
				e.submitTask(backendJob{turn: e.tracker.Begin("没有，就这个。", false)}, call, e.tools.byName[call.Name])
			})
			revisionRequest(t, q)
			e.post(func() {
				turn := e.tracker.Begin("报个价。", false)
				e.commitTurn(turn)
				e.startBackend(turn, "caller")
			})
			waitFor(t, "short price retry", 4*time.Second, func() bool { return strings.Contains(c.allOutput(), "。") })
			if got := c.allOutput(); strings.ContainsAny(got, "元0123456789") || !strings.Contains(got, "核算") {
				t.Fatalf("spoke unverified price: %q", got)
			}
		})
	}
}

func TestShortPriceRequestKeepsReadyResult(t *testing.T) {
	for name, args := range shortPricePlans {
		t.Run(name, func(t *testing.T) {
			e, task, _ := confirmedComparison(t)
			task.Request.Arguments = json.RawMessage(args)
			task.Result.Output = json.RawMessage(`{"status":"quote","currency":"CNY","total":10721,"lines":[]}`)
			if name == "comparison" {
				task.Result.Output = json.RawMessage(`{"status":"quote","currency":"CNY","total":10721,"lines":[],"variants":[{"label":"300万","total":10541},{"label":"400万","total":10721}]}`)
			}
			e.userOpen = true
			for _, text := range []string{"报个价。", "麻烦报一下总价。", "报价是多少？", "那帮我说下总保费。"} {
				turn := &Turn{Transcript: text, interruption: &live.InterruptionContext{ItemID: "ack", Request: "没有，就这个。"}}
				if e.reusableQuoteID(turn) != task.ID || e.directQuoteReply(turn) == "" || !turn.ackOnly {
					t.Errorf("lost active quote for %q", text)
				}
			}
			e.onTaskDone(task)
			e.specTurn = e.beginCallerTurn("报个价。", true)
			e.userOpen = false
			if !e.handleExplicitQuote("报个价。") || !e.lastCommitted.ackOnly || e.tools.delivered != 1 || e.tools.lastResult != task || e.tools.quoteRevision != nil || len(e.tools.deliveries) != 0 || !strings.Contains(e.tracker.Current().Readout, "10721") {
				t.Fatalf("missing authoritative callback: count=%d readout=%q", e.tools.delivered, e.tracker.Current().Readout)
			}
		})
	}
}

func TestShortPriceRequestPreservesOtherIntent(t *testing.T) {
	e, task, _ := confirmedComparison(t)
	e.userOpen = true
	e.onTaskDone(task)
	for _, text := range []string{"报个价，免赔额是什么意思？", "报个价，再把车损险去掉。", "不要报价。", "报个价对比一下。", "三者险多少钱？", "报案。", "那四百万呢？", "算一下默认方案的总价。", "报价单怎么发？", "多少钱？"} {
		if e.handleExplicitQuote(text) || e.waitingQuoteID(&Turn{Transcript: text}) != "" {
			t.Errorf("lost new question or change %q", text)
		}
	}
	e.tools.quoteRevision = &pendingQuoteRevision{ID: "newer"}
	if e.handleExplicitQuote("报个价。") || e.waitingQuoteID(&Turn{Transcript: "报个价。"}) != "" {
		t.Fatal("reused a stale result")
	}
}

// Simulate the provider's pre-commit tool call arriving for a new price
// request. Even if a continuation is requested without coalescing metadata
// the empty-transcript turn must never ask a second model for an amount.
func TestShortPriceToolContinuationCannotInventTotal(t *testing.T) {
	opts := quoteConfig()
	c := newCollector(opts.Cfg.ClientRate)
	q := &blockedRevisionQuote{requests: make(chan tools.Request, 4)}
	e := startQuoteEngine(t, opts, Deps{ASR: newTrailingASR(""), LLM: &oneDeltaLLM{text: "一共10901元。"}, Emit: c.emit}, q)
	e.post(func() {
		call := revisionCall(shortPricePlans["preview"])
		e.submitTask(backendJob{turn: e.tracker.Begin("没有，就这个。", false)}, call, e.tools.byName[call.Name])
	})
	revisionRequest(t, q)
	e.post(func() {
		turn := e.tracker.Begin("报个价。", true)
		e.commitTurn(turn)
		call := revisionCall(`{}`)
		call.ID = "retry"
		output, _, _ := e.submitTask(backendJob{turn: turn}, call, e.tools.byName[call.Name])
		e.resumeToolSpeech(&pendingResponse{turn: turn, calls: []provider.ToolCall{call}, outputs: map[string]string{call.ID: output}, createdAt: time.Now(), server: true})
	})
	waitFor(t, "guarded continuation", 4*time.Second, func() bool { return strings.Contains(c.allOutput(), "。") })
	if got := c.allOutput(); strings.ContainsAny(got, "元0123456789") || !strings.Contains(got, "核算") {
		t.Fatalf("provider invented a second price: %s", got)
	}
}

func TestShortPriceSpeculationAndCallbackOwnership(t *testing.T) {
	e, task, _ := confirmedComparison(t)
	spec := e.tracker.Begin("报个价。", true)
	if got := e.directQuoteReply(spec); got == "" || !spec.ackOnly || spec.Committed() {
		t.Fatal("unguarded speculative retry")
	}
	e.commitTurn(spec)
	call := revisionCall(`{"configs":[{"三者险":"400万"}]}`)
	call.ID = "provider-retry"
	e.onServerCalls(backendJob{turn: spec}, []provider.ToolCall{call})
	if task.Cancelled() || e.tools.quoteRevision != nil || e.tools.quoteRevisionSerial != 1 || e.tools.coalesced[task.ID] == nil {
		t.Fatal("provider retry replaced live quote")
	}
	next := &Turn{originRequest: spec.Transcript, continuationOrigin: taskOriginFromTurn(spec), QuoteResult: true}
	if got := e.directQuoteReply(next); got != "" || next.ackOnly {
		t.Fatal("suppressed a real tool price")
	}
	next.QuoteResult = false
	next.originRequest = "报个价，免赔额是什么意思？"
	if got := e.directQuoteReply(next); got != "" || next.ackOnly {
		t.Fatal("suppressed a mixed request")
	}
}
