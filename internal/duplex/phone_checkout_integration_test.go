package duplex

import (
	"strings"
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/chuanmingliu/golive/internal/tools"
)

func TestCheckoutCorrectionWithRenderedPrompt(t *testing.T) {
	prompt, err := tools.ParseUserPrompt([]byte(`{"enabled":true,"template":"当前指导。请结合上一轮的投保情况回答。"}`))
	if err != nil {
		t.Fatal(err)
	}
	opts := quoteConfig()
	c := newCollector(opts.Cfg.ClientRate)
	e := startQuoteEngine(t, opts, Deps{ASR: newTrailingASR(""), LLM: &oneDeltaLLM{text: "好嘞，您点开车险管家发的报价链接。"}, Emit: c.emit}, &statusQuote{status: "quote"})
	e.post(func() {
		e.userPrompt = prompt
		e.history = []provider.Message{{Role: provider.RoleUser, Content: "那后面怎么购买？"}, {Role: provider.RoleAssistant, Content: checkoutSteps}}
		turn := e.tracker.Begin("我说怎么购买。", false)
		e.commitTurn(turn)
		e.startBackend(turn, "caller")
	})
	waitFor(t, "checkout repair", 4*time.Second, func() bool { return strings.ContainsAny(c.allOutput(), "？。") })
	if reply := c.allOutput(); strings.Contains(reply, checkoutSteps) || strings.Contains(reply, "发个链接") || !strings.Contains(reply, "投保") {
		t.Fatalf("repair repeated or lost guidance: %q", reply)
	}
}
