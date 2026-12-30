package duplex

import (
	"strings"
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/tools"
)

func baseLimitReceipt(e *Engine) {
	ts := e.tools
	tool := ts.byName["quote_total"]
	tool.Name, tool.Async = "quote_total", true
	tool.Speech = &tools.QuoteSpeech{ConfirmRevisions: true}
	ts.byName[tool.Name] = tool
	ts.quoteBrief = comparisonChoiceEngine().tools.quoteBrief
	ts.quotedSelection = true
	ts.quoteRevisionSerial = 0
	ts.quoteTaskRevision = 0
	ts.quoteTaskID = "base"
	task := &tools.Task{ID: ts.quoteTaskID, Tool: tool}
	task.Request.Memory, task.Request.MemoryVersion = e.memorySnapshot()
	task.Request.QuotePlanVersion = e.quotePlanVersion("quote_total")
	task.Request.Arguments = []byte(`{}`)
	task.Result.Output = []byte(`{"status":"quote","currency":"CNY","total":3600,"selection":{"三者险":"200万","车损险":true},"lines":[{"coverage":"三者险","choice":"200万","premium":1100},{"coverage":"车损险","choice":"55万","premium":2500}]}`)
	ts.lastResult, ts.lastResultComplete, ts.lastResultTurn = task, true, "readout"
	ts.quoteDelivery = &quoteDelivery{task: task, status: "complete", initialTurn: ts.lastResultTurn}
}

func priorLimitChange(e *Engine) {
	ts := e.tools
	ts.confirmedRevision = "revision-1"
	ts.quoteRevisionSerial = 1
	ts.quoteTaskRevision = 1
	ts.quoteTaskSingleRevision = true
	ts.lastResult.Request.Arguments = []byte(`{"config":{"三者险":"200万","车损险":true}}`)
	e.requestedLiability.hear("三者险如果换成两百万。", e.liabilityOptions())
}

func TestLimitProposalNarrowScope(t *testing.T) {
	const change = "三者险如果换成四百万。"
	const extra = "那三百万的也帮我算一下，其他都不变。"
	for _, tc := range []struct {
		name, text string
		modify     func(*Engine)
		ok         bool
	}{
		{"named", change, nil, true},
		{"extra after prior change", extra, priorLimitChange, true},
		{"topic alone", extra, func(e *Engine) { e.requestedLiability.hear("三者险两百万。", e.liabilityOptions()) }, false},
		{"stale callback", extra, func(e *Engine) {
			priorLimitChange(e)
			d := e.tools.quoteDelivery
			d.status = "pending"
			e.tools.lastResultComplete = false
			d.total = quoteTotalPlayback{amount: "3600", owner: "stale", pending: true}
		}, false},
		{"wrong amount", extra, func(e *Engine) {
			priorLimitChange(e)
			d := e.tools.quoteDelivery
			d.status = "pending"
			e.tools.lastResultComplete = false
			d.total = quoteTotalPlayback{amount: "910", owner: "readout", pending: true}
		}, false},
		{"bad memory", change, func(e *Engine) {
			e.tools.memory = tools.NewMemory(map[string]any{"quote": map[string]any{"三者险": "100万", "车损险": true}})
		}, false},
		{"no context", extra, nil, false},
		{"shifted topic", extra, func(e *Engine) {
			e.requestedLiability.hear("三者险两百万。", e.liabilityOptions())
			e.requestedLiability.hear("车损呢？", e.liabilityOptions())
		}, false},
		{"started speculation", change, func(e *Engine) { e.specTurn = &Turn{}; e.specTurn.MarkFirstContentOut() }, false},
		{"unknown tier", "三者险如果改成六百万。", nil, false},
		{"unchanged", "三者险如果改成两百万。", nil, false},
		{"question", "三者险如果改成三百万？", nil, false},
		{"followup", "三者险如果改成三百万，免赔额是什么意思？", nil, false},
		{"extra clause", "三者险如果改成三百万，再去掉车损险。", nil, false},
		{"uncertain", "三者险如果改成三百万或者四百万。", nil, false},
		{"negated", "三者险如果改成三百万就不要算了。", nil, false},
		{"ambiguous number", "三者险如果改成三四百万。", nil, false},
		{"no confirmation", change, func(e *Engine) { e.tools.byName["quote_total"].Speech.ConfirmRevisions = false }, false},
		{"old plan", change, func(e *Engine) { e.tools.lastResult.Request.QuotePlanVersion++ }, false},
		{"pending", change, func(e *Engine) { e.tools.quoteRevision = &pendingQuoteRevision{ID: "previous"} }, false},
		{"stale version", change, func(e *Engine) { e.tools.quoteRevisionSerial++ }, false},
		{"unverified result", change, func(e *Engine) { e.tools.lastResult.Result.Output = []byte(`{"status":"quote","total":1222}`) }, false},
		{"other price", change, func(e *Engine) { e.tools.lastResult.Result.Output = []byte(tierReceipt) }, false},
		{"cancelled", change, func(e *Engine) { e.tools.lastResult.Cancel() }, false},
		{"unrelated interruption", change, func(e *Engine) { e.pendingInterruption = &live.InterruptionContext{ItemID: "unrelated"} }, false},
		{"waiting answer", change, func(e *Engine) { e.waitingAnswer = &toolWaitingAnswer{} }, false},
		{"ongoing", change, func(e *Engine) { e.tools.tasks = map[string]*tools.Task{"new": {ID: "new"}} }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := comparisonChoiceEngine()
			e.opts.Cfg.Duplex.QuoteInterruptionRecovery = true
			baseLimitReceipt(e)
			if tc.modify != nil {
				tc.modify(e)
			}
			e.requestedLiability.hear(tc.text, e.liabilityOptions())
			if got := e.limitProposal(tc.text); (got != "") != tc.ok {
				t.Fatalf("proposal=%s", got)
			}
		})
	}
}

func TestLimitProposalReadback(t *testing.T) {
	for _, tc := range []struct {
		name, text, want string
		extra, cut       bool
	}{
		{"conditional", "三者险如果改成三百万。", "三者险改成300万", false, false},
		{"cut", "那四百万的也帮我算一下，其他都不变。", "三者险400万", true, true},
		{"inference", "请300万那档也给我算一下。", "三者险300万", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := quoteConfig()
			opts.Cfg.Duplex.QuoteInterruptionRecovery = true
			c := newCollector(opts.Cfg.ClientRate)
			q := &comparisonDispatchExecutor{requests: make(chan tools.Request, 2)}
			e := startQuoteEngine(t, opts, Deps{ASR: newTrailingASR(""), LLM: &oneDeltaLLM{text: "不应调用"}, Emit: c.emit}, q)
			e.SeedMemory(map[string]any{"quote": map[string]any{"三者险": "200万", "车损险": true}})
			result := make(chan string, 1)
			e.post(func() {
				baseLimitReceipt(e)
				ts := e.tools
				if tc.extra {
					priorLimitChange(e)
					e.startQuoteDelivery(ts.lastResult, &Turn{ID: ts.lastResultTurn, QuoteResult: true})
					ts.lastResultComplete = false
				}
				if tc.cut {
					ts.lastResultComplete, ts.lastResultCut = false, true
					ts.quoteDelivery.status = "interrupted"
					e.pendingInterruption = &live.InterruptionContext{ItemID: ts.lastResultTurn, Request: "给我报个价。"}
				}
				receipt, price, confirmed := ts.quoteDelivery, ts.quoteDelivery.total, ts.confirmedRevision
				before, version := e.memorySnapshot()
				e.onFinalTranscript(nil, tc.text)
				pending := ts.quoteRevision
				after, v := e.memorySnapshot()
				if pending == nil || ts.confirmedRevision != confirmed || string(before) != string(after) || version != v || ts.async != 0 || len(ts.tasks) != 0 ||
					ts.quoteDelivery != receipt || receipt.status != "paused" || receipt.task != ts.lastResult ||
					receipt.total.owner != price.owner || receipt.total.pending != price.pending || receipt.total.amount != price.amount {
					result <- revisionReply("bad_stage", string(after), pending)
					return
				}
				if tc.extra {
					if len(pending.Config) != 0 || len(pending.Configs) != 1 || pending.Configs[0]["三者险"] != strings.TrimPrefix(tc.want, "三者险") {
						result <- "invalid comparison"
						return
					}
				} else if len(pending.Configs) != 0 || pending.Config["三者险"] != "300万" || pending.Selection["车损险"] != true {
					result <- "invalid pending change"
					return
				}
				result <- ""
			})
			if got := <-result; got != "" {
				t.Fatal(got)
			}
			waitFor(t, "readback", 3*time.Second, func() bool {
				return strings.Contains(c.allOutput(), tc.want) || strings.Contains(c.allOutput(), "不应调用")
			})
			e.post(func() {
				for _, m := range e.history {
					if m.Name == "quote_total" && m.ToolCallID != "" && strings.Contains(m.Content, "awaiting_confirmation") {
						result <- ""
						return
					}
				}
				result <- "no tool receipt in history"
			})
			if out := <-result; out != "" {
				t.Fatal(out)
			}
			if got := c.allOutput(); !strings.Contains(got, tc.want) || strings.Contains(got, "不应调用") || len(q.requests) != 0 {
				t.Fatalf("unexpected tool or reply %q", got)
			}
		})
	}
}
