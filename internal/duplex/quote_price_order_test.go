package duplex

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestUpdatedPriceBeforeInheritedCoverage(t *testing.T) {
	for _, tc := range []struct {
		later string
		first bool
	}{
		{"", true}, {"免赔额是什么意思？", true}, {"最后报总价。", false}, {"再说方案的保障范围。", false},
	} {
		e, task, _ := repeatedPlan(t)
		e.opts.Cfg.Duplex.QuoteInterruptionRecovery = true
		task.Request.Arguments = json.RawMessage(`{"config":{"三者险":"300万"}}`)
		task.Result.Output = json.RawMessage(motorCurrentPrice)
		e.tools.readoutScope = quoteScopeRequestState{task: task.ID, revisedBreakdown: true}
		e.rememberQuoteScope(&Turn{Transcript: "改完总价多少？"})
		if tc.later != "" {
			e.rememberQuoteScope(&Turn{Transcript: tc.later})
		}
		turn := &Turn{ID: "cb", QuoteResult: true, Scripted: true}
		e.startQuoteDelivery(task, turn)
		d := turn.quoteDelivery
		parts, price := d.remainingQuoteParts()
		if len(parts) != 7 || (price == 0) != tc.first || price < 0 || !strings.Contains(parts[price], "10541元") {
			t.Fatalf("order %q %v index=%d scope=%+v", tc.later, parts, price, e.tools.readoutScope)
		}
		if tc.first {
			e.noteQuotePlayback(turn, PlaybackReport{SpokenText: parts[0] + "三者", completedText: parts[0]}, true)
			remaining, newPrice := d.remainingQuoteParts()
			if newPrice != -1 || len(remaining) != 6 || !strings.Contains(strings.Join(remaining, ""), "三者险300万") {
				t.Fatalf("wrong outstanding items: %q", remaining)
			}
		}
	}
}
