package duplex

import (
	"strings"
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/chuanmingliu/golive/internal/tools"
)

func setUpRiderBase(e *Engine) {
	baseLimitReceipt(e)
	opts := e.quoteSchema().Options
	opts[driverMedical] = []string{"共享保额", "10万"}
	opts[passengerMedical] = []string{"共享保额", "10万"}
	e.history = append(e.history, provider.Message{Role: provider.RoleUser, Content: "医保外用药这块怎么选？"})
}

func TestSharedProposalBeforeReadback(t *testing.T) {
	opts := quoteConfig()
	opts.Cfg.Duplex.QuoteInterruptionRecovery = true
	c := newCollector(opts.Cfg.ClientRate)
	q := &comparisonDispatchExecutor{requests: make(chan tools.Request, 2)}
	e := startQuoteEngine(t, opts, Deps{ASR: newTrailingASR(""), LLM: &oneDeltaLLM{text: "不应调用"}, Emit: c.emit}, q)
	e.SeedMemory(map[string]any{"quote": map[string]any{"三者险": "200万", "车损险": true}})
	result := make(chan string, 1)
	e.post(func() {
		setUpRiderBase(e)
		before, v := e.memorySnapshot()
		e.onFinalTranscript(nil, "三项，都按共享保额加上。")
		ts := e.tools
		r := ts.quoteRevision
		after, w := e.memorySnapshot()
		if r == nil || len(r.Config) != 3 || r.Config[thirdPartyMedical] != "共享保额" || r.Config[driverMedical] != "共享保额" || r.Config[passengerMedical] != "共享保额" || r.Selection["三者险"] != "200万" || v != w || string(before) != string(after) || len(ts.tasks) != 0 || ts.async != 0 || ts.confirmedRevision != "" {
			result <- "missing or unsafe draft"
			return
		}
		_, out := e.prepareQuoteRevision(&Turn{ID: r.TurnID, Transcript: "重新报个总价。"}, revisionCall(confirmationArgs(r.ID, "confirm")))
		if !strings.Contains(out, "awaiting_confirmation") {
			result <- "same turn confirmed"
			return
		}
		result <- ""
	})
	if err := <-result; err != "" {
		t.Fatal(err)
	}
	waitFor(t, "rider readback", time.Second*3, func() bool {
		return strings.Contains(c.allOutput(), "共享保额") || strings.Contains(c.allOutput(), "不应调用")
	})
	if strings.Contains(c.allOutput(), "不应调用") || len(q.requests) != 0 {
		t.Fatal("unexpected model or price submission", c.allOutput())
	}
}

func TestSharedProposalGuards(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		ok         bool
	}{
		{"current", "三项都按共享保额加上。", true},
		{"named", "三项医保外用药都按共享保额加上。", true},
		{"no topic", "三项都按共享保额加上。", false},
		{"declined", "三项都按共享保额加上。", false},
		{"new topic", "三项都按共享保额加上。", false},
		{"question", "三项都按共享保额加上？", false},
		{"mixed", "三项都按共享保额加上，还要变更车损险。", false},
		{"stale", "三项都按共享保额加上。", false},
		{"pending", "三项都按共享保额加上。", false},
		{"unsupported", "三项都按共享保额加上。", false},
		{"unpaid", "三项都按共享保额加上。", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := comparisonChoiceEngine()
			e.opts.Cfg.Duplex.QuoteInterruptionRecovery = true
			setUpRiderBase(e)
			switch tc.name {
			case "no topic", "named":
				e.history = nil
			case "declined":
				e.history = append(e.history, provider.Message{Role: provider.RoleUser, Content: "不要加医保外用药。"})
			case "new topic":
				e.history = append(e.history, provider.Message{Role: provider.RoleUser, Content: "车损险呢？"})
			case "stale":
				e.tools.quoteRevisionSerial++
			case "pending":
				e.tools.quoteRevision = &pendingQuoteRevision{ID: "prior"}
			case "unsupported":
				delete(e.quoteSchema().Options, driverMedical)
			case "unpaid":
				e.tools.quoteDelivery.total.pending = true
			}
			if got := e.sharedRiderProposal(tc.text); (got != "") != tc.ok {
				t.Fatalf("proposal %q", got)
			}
		})
	}
}
