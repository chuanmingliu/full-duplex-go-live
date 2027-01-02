package duplex

import (
	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/chuanmingliu/golive/internal/tools"
	"testing"
	"time"
)

func TestSavedPriceAfterSplitInstruction(t *testing.T) {
	opts := quoteConfig()
	opts.Cfg.Duplex.InterruptionRecovery = true
	opts.Cfg.Duplex.QuoteInterruptionRecovery = true
	c := newCollector(opts.Cfg.ClientRate)
	q := &blockedRevisionQuote{requests: make(chan tools.Request, 2)}
	e := startQuoteEngine(t, opts, Deps{ASR: newTrailingASR(""), LLM: &oneDeltaLLM{text: "我这就查。"}, Emit: c.emit}, q)
	done := make(chan bool, 1)
	e.post(func() {
		e.tools.quoteBrief = &tools.QuoteBrief{Plan: "saved", Default: map[string]any{"车损险": true}}
		for _, s := range []string{"那后面，怎么购买？", "我说怎么购买。", "按默认方案。", "你先把。"} {
			if e.handleExplicitQuote(s) {
				done <- false
				return
			}
			e.history = append(e.history, provider.Message{Role: provider.RoleUser, Content: s})
		}
		e.pendingInterruption = &live.InterruptionContext{ItemID: "prior", Request: "怎么投保？", Completed: "核对车辆信息，", Segment: "确认后按提示付款。"}
		text := "默认方案，总价是多少？"
		e.startSpeculativeTurn(text)
		if e.tools.async != 0 {
			done <- false
			return
		}
		e.speechEndAt = time.Now()
		e.onFinalTranscript(nil, text)
		done <- e.tools.async == 1 && e.pendingQuoteID() != "" && e.obligations.pending() && !e.canQuoteDefault(text)
	})
	if !<-done {
		t.Fatal("missing default request or lost the unfinished purchase explanation")
	}
	if req := revisionRequest(t, q); string(req.Arguments) != "{}" {
		t.Fatal(string(req.Arguments))
	}
}

func TestSavedPriceRequiresCompleteNamedRequest(t *testing.T) {
	e := confirmationEngine()
	e.tools.lastResult = nil
	e.tools.memory = tools.NewMemory(nil)
	e.tools.quoteBrief = &tools.QuoteBrief{Plan: "saved", Default: map[string]any{"车损险": true}}
	e.history = []provider.Message{{Role: provider.RoleUser, Content: "怎么买车险？"}, {Role: provider.RoleUser, Content: "那就按这份默认方案。"}}
	e.lastCommitted = &Turn{ID: "prefix", Transcript: "您先把"}
	for _, q := range []string{"请问默认方案的总保费是多少？", "默认方案总价多少？", "那默认方案一年多少钱？"} {
		if !e.canQuoteDefault(q) {
			t.Error("missed", q)
		}
	}
	for _, q := range []string{"多少钱？", "按默认方案。", "默认方案多少天？", "默认方案总价多少？先别算。", "三者险默认方案多少钱？", "总保费是多少？", "不用默认方案，给我报价。"} {
		if e.canQuoteDefault(q) {
			t.Error("unjustified action", q)
		}
	}
	for _, prior := range []string{"别按默认方案。", "您先把三者改一下。", "对比一下。", "先不报价。", "给我把车损险去掉。"} {
		e.lastCommitted.Transcript = prior
		if e.canQuoteDefault("默认方案的总价是多少？") {
			t.Error("ignored prior", prior)
		}
	}
}
