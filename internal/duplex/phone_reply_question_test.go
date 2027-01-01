package duplex

import (
	"strings"
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/tools"
)

func TestQuestionLeadWaitsForFinal(t *testing.T) {
	for _, tc := range []struct{ final, want string }{
		{"请问。", "您说。"},
		{"请问，您怎么称呼？", "我姓林。"},
	} {
		t.Run(tc.final, func(t *testing.T) {
			opts := quoteConfig()
			opts.Speculative = true
			c := newCollector(opts.Cfg.ClientRate)
			q := &blockedRevisionQuote{requests: make(chan tools.Request, 1)}
			e := startQuoteEngine(t, opts, Deps{ASR: newTrailingASR(""), LLM: &oneDeltaLLM{text: "我姓林。"}, Emit: c.emit}, q)
			started := make(chan *Turn, 1)
			e.post(func() {
				e.startSpeculativeTurn("请问。")
				started <- e.specTurn
			})
			spec := <-started
			if spec == nil {
				t.Fatal("speculation did not start")
			}
			waitFor(t, "speculative answer prepared", 2*time.Second, func() bool {
				spec.mu.Lock()
				defer spec.mu.Unlock()
				return spec.Response != ""
			})
			if c.audioMS() != 0 || c.allOutput() != "" {
				t.Fatal("played a reply to an interim transcript")
			}
			e.post(func() { e.onFinalTranscript(nil, tc.final) })
			waitFor(t, "final answer", 3*time.Second, func() bool {
				return c.audioMS() > 0 && strings.Contains(c.allOutput(), "。")
			})
			if got := c.allOutput(); got != tc.want {
				t.Fatalf("after %q got %q, want %q", tc.final, got, tc.want)
			}
		})
	}
}

func TestQuestionLeadPreservesOtherWork(t *testing.T) {
	e := confirmationEngine()
	lead := &Turn{Transcript: "请问。"}
	if !e.questionLead(lead) {
		t.Fatal("missed finished question lead")
	}
	for _, text := range []string{"请问", "请问，", "请问。保额是什么意思？", "请问您怎么称呼？", "我想问一下。", "两个都听到了，请问。"} {
		if e.questionLead(&Turn{Transcript: text}) {
			t.Errorf("took over %q", text)
		}
	}
	e.waitingAnswer = &toolWaitingAnswer{}
	if e.questionLead(lead) {
		t.Fatal("replaced a waiting answer")
	}
	e.waitingAnswer = nil
	e.pendingInterruption = &live.InterruptionContext{ItemID: "prior", Request: "保额是什么意思？"}
	if e.questionLead(lead) {
		t.Fatal("replaced an interrupted answer")
	}
	e.pendingInterruption = nil
	e.tools.quoteRevision = &pendingQuoteRevision{ID: "draft"}
	if e.questionLead(lead) {
		t.Fatal("bypassed a pending change")
	}
	for _, ready := range []bool{false, true} {
		e, _ := queuedStatusComparison(t, ready)
		if e.questionLead(lead) {
			t.Fatalf("bypassed comparison, ready=%v", ready)
		}
	}
}
