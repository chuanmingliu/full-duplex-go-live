package duplex

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/chuanmingliu/golive/internal/tools"
)

const freshResult = `{"status":"quote","currency":"CNY","total":1399.7,"selection":{"三者险":"400万","车损险":true},"lines":[{"coverage":"三者险","choice":"400万","premium":155},{"coverage":"车损险","premium":1244.7}]}`

func freshPriceTurn(t *testing.T, request, output string) (*Engine, *Turn) {
	t.Helper()
	e := quotedTierEngine()
	ts := e.tools
	task := ts.lastResult
	ts.quoteTaskSingleRevision = true
	task.Request.Arguments = json.RawMessage(`{"config":{"三者险":"400万"}}`)
	task.Result.Output = json.RawMessage(output)
	turn := &Turn{ID: "cb", QuoteResult: true, originRequest: request}
	if !e.canReadCurrentQuote(turn, task) {
		t.Fatal("current quote rejected")
	}
	e.startQuoteDelivery(task, turn)
	return e, turn
}

func TestCurrentPriceCutDoesNotManufactureCompletion(t *testing.T) {
	for _, tc := range []struct {
		heard   string
		pending bool
	}{
		{"", true}, {"总保费是1399", true}, {"三者险保费是1399.7元。", true}, {"总保费是1399.7元。", false},
	} {
		e, turn := freshPriceTurn(t, "重新报价。", freshResult)
		d := turn.quoteDelivery
		if !e.prepareCurrentPrice(turn) {
			t.Fatal("not prepared")
		}
		turn.Scripted = true
		parts, i := d.remainingQuoteParts()
		if i != 0 || len(parts) != 2 || !strings.Contains(parts[1], "400万") {
			t.Fatalf("price and selection %v", parts)
		}
		if !turn.Timings().FirstReadoutOut.IsZero() {
			t.Fatal("text is not playback")
		}
		e.noteQuotePlayback(turn, PlaybackReport{SpokenText: strings.Join(parts, ""), completedText: tc.heard}, true)
		if d.total.pending != tc.pending || d.coverageRemaining() != 1 {
			t.Fatalf("%q: %+v", tc.heard, d)
		}
		q := &Turn{ID: "ask", Transcript: "免赔额是什么意思？"}
		e.quoteRecoveryPrompt(q)
		e.noteQuotePlayback(q, PlaybackReport{SpokenText: "免赔额是自己承担的金额。"}, false)
		left, _ := d.remainingQuoteParts()
		if strings.Contains(strings.Join(left, ""), "1399.7") != tc.pending || !strings.Contains(strings.Join(left, ""), "400万") {
			t.Fatal(left)
		}
	}
}

func TestCurrentPriceScopeAndSafety(t *testing.T) {
	for _, tc := range []struct {
		request         string
		priceIdx, parts int
	}{
		{"只报总价。", 0, 1}, {"然后重新报个总价。", 0, 1}, {"先说都有什么保障，再报价格。", 1, 2},
	} {
		e, turn := freshPriceTurn(t, tc.request, freshResult)
		if !e.prepareCurrentPrice(turn) {
			t.Fatal(tc.request)
		}
		parts, i := turn.quoteDelivery.remainingQuoteParts()
		if len(parts) != tc.parts || i != tc.priceIdx {
			t.Errorf("%s: %v at %d", tc.request, parts, i)
		}
	}
	for _, pair := range [][2]string{{"CNY", "USD"}, {"1399.7", "1399.723"}, {`"status":"quote"`, `"status":"quote","compare":true`}, {`"choice":"400万"`, `"choice":"200万"`}, {`"premium":155`, `"premium":null`}, {`"total":1399.7`, `"skipped":["车损险"],"total":1399.7`}} {
		e, turn := freshPriceTurn(t, "重新报价。", strings.Replace(freshResult, pair[0], pair[1], 1))
		if e.prepareCurrentPrice(turn) {
			t.Errorf("accepted %s", pair[1])
		}
	}
	for _, mutate := range []func(*Engine, *Turn, *tools.Task){
		func(e *Engine, _ *Turn, _ *tools.Task) { e.tools.quoteRevisionSerial++ },
		func(_ *Engine, t *Turn, _ *tools.Task) { t.Readout = "custom" },
		func(_ *Engine, _ *Turn, task *tools.Task) { task.Request.QuotePlanVersion++ },
		func(e *Engine, _ *Turn, _ *tools.Task) { e.opts.Cfg.Duplex.QuoteInterruptionRecovery = false },
	} {
		e, turn := freshPriceTurn(t, "重新报价。", freshResult)
		task := turn.quoteDelivery.task
		mutate(e, turn, task)
		if e.canReadCurrentQuote(turn, task) {
			t.Fatal("stale or configured quote")
		}
	}
}
