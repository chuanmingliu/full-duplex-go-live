package duplex

import (
	"github.com/chuanmingliu/golive/internal/live"

	"strings"
	"testing"
	"time"
)

func TestClaimProcedureAcrossInterruptedAnswer(t *testing.T) {
	for _, tc := range []struct {
		name, input string
		separate    bool
		direct      bool
	}{
		{"ordinary", "出险后如何报案？", false, true},
		{"queued", "异地出险报案，怎么弄？", true, true},
		{"embedded", "异地出险报案，怎么弄？", false, false},
		{"several", "异地出险怎么报案，车要不要挪？", true, false},
		{"unrelated", "怎么购买？", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := quoteConfig()
			c := newCollector(opts.Cfg.ClientRate)
			e := startQuoteEngine(t, opts, Deps{ASR: newTrailingASR(""), LLM: &oneDeltaLLM{text: "按现场情况处理。"}, Emit: c.emit}, &statusQuote{status: "quote"})
			e.post(func() {
				turn := e.tracker.Begin(tc.input, false)
				if tc.name != "ordinary" {
					turn.interruption = &live.InterruptionContext{}
					turn.separateRecovery = tc.separate
				}
				e.commitTurn(turn)
				e.startBackend(turn, "caller")
			})
			waitFor(t, "claim procedure", 4*time.Second, func() bool { return strings.Contains(c.allOutput(), "。") })
			if got := c.allOutput(); tc.direct != strings.Contains(got, claimContact) {
				t.Fatalf("reply %q, expected direct=%v", got, tc.direct)
			}
		})
	}
}
