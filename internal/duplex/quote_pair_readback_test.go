package duplex

import (
	"strings"
	"testing"

	"github.com/chuanmingliu/golive/internal/provider"
)

func TestPricePairFollowingCompletedLimit(t *testing.T) {
	for _, mode := range []string{"verified", "digits", "cut base", "other topic", "compound base", "wrong base", "changed quote", "wrong pair", "missing tier", "no receipt", "cut prompt", "changed spoken", "changed question", "stale", "count", "conditional"} {
		t.Run(mode, func(t *testing.T) {
			e, _, _, _ := newAckHandoffTest(t)
			e.opts.Delegation = ""
			e.opts.Cfg.Duplex.InterruptionRecovery = true
			e.opts.Cfg.Duplex.QuoteInterruptionRecovery = true
			e.deps.LLM = &oneDeltaLLM{}
			e.tools = comparisonChoiceEngine().tools
			baseLimitReceipt(e)
			previous, played, request, approval := "这个价里三者险是多少保额的？", "三者险的保额是200万，保费是1305元。", splitComparisonRequest, fullComparisonApproval
			switch mode {
			case "digits":
				previous = "三者险的保额是多少？"
				request = "那，300万跟400万各多少钱？"
			case "other topic":
				previous = "医保外用药的保额是多少？"
			case "compound base":
				played += "也可以看三百万。"
			case "wrong base":
				played = "三者险保一百万。"
			case "wrong pair":
				request = "那一百万和三百万各多少钱？"
			case "conditional":
				request = "如果不保车损，那三百万和四百万分别多少钱？"
			case "count":
				approval = "没有其他调整，就这两档比较一下。"
			}
			prev := e.tracker.Begin(previous, false)
			e.commitTurn(prev)
			prev.SetSpoken(played)
			if mode != "cut base" {
				prev.markCompletedNaturally()
			}
			stage := e.tracker.Begin(request, false)
			e.commitTurn(stage)
			call := revisionCall(twoLimitArgs)
			call.ID = "stage"
			_, out := e.prepareQuoteRevision(stage, call)
			p := &pendingResponse{turn: stage, server: true, calls: []provider.ToolCall{call}, outputs: map[string]string{call.ID: out}}
			switch mode {
			case "changed quote":
				e.tools.lastResult.Result.Output = []byte(`{"status":"quote","currency":"CNY","total":3200}`)
			case "missing tier":
				e.quoteSchema().Options["三者险"] = []string{"200万", "400万"}
			case "no receipt":
				delete(p.outputs, "stage")
			}
			prompt := e.quotePromptReply(p)
			switch mode {
			case "verified", "digits", "cut prompt", "changed spoken", "changed question", "stale", "count":
				if !strings.HasPrefix(prompt, "原方案三者险200万，再对比300万和400万，") || !strings.HasSuffix(prompt, "？") {
					t.Fatalf("prompt=%q prior=%q revision=%+v", prompt, stage.priorLiabilityLimit, e.tools.quoteRevision)
				}
			default:
				if prompt != "" {
					t.Fatalf("unexpected readback %q", prompt)
				}
				return
			}
			reply := e.tracker.Begin("", false)
			reply.quotePrompt = prompt
			reply.originRequest = request
			reply.continuationOrigin = taskOrigin{turnID: stage.ID}
			e.bindStageReadback(p, reply)
			if mode == "changed question" {
				prompt = strings.Replace(prompt, "？", "，车损不保？", 1)
				e.tools.quoteRevision.readback.prompt = prompt
			}
			if mode == "changed spoken" {
				prompt = strings.Replace(prompt, "300万", "100万", 1)
			}
			reply.SetSpoken(prompt)
			if mode != "cut prompt" {
				reply.markCompletedNaturally()
			}
			if mode == "stale" {
				e.tools.quoteRevisionSerial++
			}
			if got := e.interruptedRepriceID(approval); (got != "") != (mode == "verified" || mode == "digits") {
				t.Fatalf("revision=%q", got)
			}
			if e.tools.async != 0 || e.tools.confirmedRevision != "" {
				t.Fatal("unexpected submission")
			}
		})
	}
}
