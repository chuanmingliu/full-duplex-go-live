package duplex

import (
	"strings"
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/chuanmingliu/golive/internal/tools"
)

const fullComparisonApproval = "没有其他调整，就这三个保额比一下。"
const splitComparisonRequest = "那三百万和，四百万，分别多少钱？"
const playedComparisonPrompt = "三者险300万和400万这两个方案已经登记好了，其他保障跟现在一样。您还有其他保障要调整吗？"

func bindCountedTestReadback(e *Engine, request, spoken string, complete bool) *Turn {
	stage := e.tracker.Begin(request, false)
	stage.interruption = &live.InterruptionContext{ItemID: "prior", Request: "这个价里三者险是多少保额的？", Completed: "三者险保额是200万。"}
	e.commitTurn(stage)
	call := revisionCall(twoLimitArgs)
	call.ID = "stage"
	_, out := e.prepareQuoteRevision(stage, call)
	p := &pendingResponse{turn: stage, server: true, calls: []provider.ToolCall{call}, outputs: map[string]string{call.ID: out}}
	reply := e.tracker.Begin("", false)
	reply.originRequest = request
	reply.continuationOrigin = taskOrigin{turnID: stage.ID}
	e.bindStageReadback(p, reply)
	reply.SetSpoken(spoken)
	if complete {
		reply.markCompletedNaturally()
	}
	return reply
}

func TestCountedComparisonFinalSubmitsOnlyAlternatives(t *testing.T) {
	opts := quoteConfig()
	opts.Cfg.Duplex.InterruptionRecovery = true
	opts.Cfg.Duplex.QuoteInterruptionRecovery = true
	c := newCollector(opts.Cfg.ClientRate)
	q := &blockedRevisionQuote{requests: make(chan tools.Request, 2)}
	e := startQuoteEngine(t, opts, Deps{ASR: newTrailingASR(""), LLM: &oneDeltaLLM{text: "这就算。"}, Emit: c.emit}, q)
	e.SeedMemory(map[string]any{"quote": map[string]any{"三者险": "200万", "车损险": true}})
	done := make(chan bool, 1)
	e.post(func() {
		baseLimitReceipt(e)
		bindCountedTestReadback(e, splitComparisonRequest, playedComparisonPrompt, true)
		e.pendingInterruption = &live.InterruptionContext{ItemID: "other", Request: "说说乘客和司机险。", Segment: "司机险"}
		before, v := e.memorySnapshot()
		e.startSpeculativeTurn(fullComparisonApproval)
		if e.tools.async != 0 {
			done <- false
			return
		}
		e.speechEndAt = time.Now()
		e.onFinalTranscript(nil, fullComparisonApproval)
		after, w := e.memorySnapshot()
		done <- e.tools.async == 1 && e.tools.confirmedRevision != "" && e.tools.quoteRevision == nil && e.obligations.pending() && string(before) == string(after) && v == w
	})
	if !<-done {
		t.Fatal("missing comparison, changed selection or lost interrupted explanation")
	}
	if req := revisionRequest(t, q); string(req.Arguments) != twoLimitArgs {
		t.Fatal(string(req.Arguments))
	}
}

func TestCountedComparisonNeedsCompleteConsentAndPlayback(t *testing.T) {
	for _, mode := range []string{"exact", "plain numeral", "cut", "other tier", "extra edit", "additional question", "question", "partial", "extra caller edit", "count", "wrong base", "unplayed base", "stale revision", "stale plan", "stale memory", "no caller scope", "changed request", "mixed", "pending change", "later caller", "new receipt", "earlier proposal"} {
		t.Run(mode, func(t *testing.T) {
			e, _, _, _ := newAckHandoffTest(t)
			e.opts.Delegation = ""
			e.opts.Cfg.Duplex.InterruptionRecovery = true
			e.opts.Cfg.Duplex.QuoteInterruptionRecovery = true
			e.deps.LLM = &oneDeltaLLM{}
			e.tools = comparisonChoiceEngine().tools
			request, spoken, text := splitComparisonRequest, playedComparisonPrompt, fullComparisonApproval
			switch mode {
			case "plain numeral":
				text = "其他都不变，按这3档比较一下。"
				spoken = "三者险300万和400万这两个档位，其他保障都按刚才的默认方案不变，您看还有别的要调整吗？"
			case "other tier":
				spoken = strings.Replace(spoken, "300万", "100万", 1)
			case "extra edit":
				spoken = "车损险去掉。" + spoken
			case "additional question":
				text += "保额是什么意思？"
			case "question":
				text = "没有其他调整，就这三个保额比一下？"
			case "partial":
				text = "其他调整，就这三个保额比一下。"
			case "extra caller edit":
				text = "没有其他调整，就这三个保额比一下，去掉车损险。"
			case "count":
				text = "没有其他调整，就这两个保额比一下。"
			case "no caller scope":
				request = "如果这几档呢？"
			case "changed request":
				request = "那一百万和四百万分别多少钱？"
			}
			reply := bindCountedTestReadback(e, request, spoken, mode != "cut")
			rev := e.tools.quoteRevision
			switch mode {
			case "wrong base":
				e.lastCommitted.interruption.Completed = "三者险保额是100万。"
			case "unplayed base":
				e.lastCommitted.interruption.Completed = ""
			case "stale revision":
				e.tools.quoteRevisionSerial++
			case "stale plan":
				e.tools.quoteBrief.Version++
			case "stale memory":
				e.tools.memory.Patch([]byte(`{"vehicle":{"value":88000}}`))
			case "mixed":
				rev.Configs[0]["车损险"] = false
			case "pending change":
				e.tools.unresolvedQuoteRequests = []unresolvedQuoteRequest{{ID: "old"}}
			case "later caller":
				e.lastCommitted = &Turn{ID: "other"}
			case "new receipt":
				reply.Revision++
			case "earlier proposal":
				e.tools.quoteBaseDefault = true
			}
			if got := e.interruptedRepriceID(text); (got != "") != (mode == "exact" || mode == "plain numeral") {
				t.Fatalf("unexpected revision %q", got)
			}
		})
	}
}
