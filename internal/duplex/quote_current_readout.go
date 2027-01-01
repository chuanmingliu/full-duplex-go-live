package duplex

import (
	"encoding/json"
	"math"
	"strings"

	"github.com/chuanmingliu/golive/internal/tools"
)

// A prepared comparison needs sections before delivery starts. A single
// price instead uses the independently resumable total and coverage.
func (e *Engine) startCurrentReadout(turn *Turn, delivery taskDelivery, current bool) bool {
	ts, task := e.tools, delivery.task
	ready := current && e.canReadCurrentQuote(turn, task)
	var comparison []string
	if ready && ts.confirmedRevision != "" && !ts.quoteTaskSingleRevision {
		comparison = e.confirmedComparisonReadout(task, delivery.origin.request)
		if len(comparison) > 0 {
			turn.Readout = strings.Join(comparison, "")
		}
	}
	e.startQuoteDelivery(task, turn)
	if current && e.playDefaultPriceRequest(turn, task) {
		return true
	}
	if len(comparison) > 0 {
		turn.quoteDelivery.preparedComparison = true
		e.playQuoteGroups(turn, comparison)
		return true
	}
	if current && (e.playRevisedBreakdown(turn) || e.playDelayedRevision(turn, delivery)) {
		return true
	}
	if ready && e.prepareCurrentPrice(turn) {
		turn.Scripted = true
		e.speakRemainingQuote(turn, turn.quoteDelivery)
		return true
	}
	return false
}

// Prepare only an active quote on the confirmed-plan path. An explicit
// readout, a stale result or an unresolved edit must keep its own handling.
func (e *Engine) canReadCurrentQuote(turn *Turn, task *tools.Task) bool {
	ts := e.tools
	return e.opts.Cfg.Duplex.QuoteInterruptionRecovery && e.confirmsQuoteRevisions() &&
		turn.QuoteResult && turn.Readout == "" && task.Tool.Name == "quote_total" &&
		!task.Cancelled() && task.Result.Err == nil && task.ID != "" && ts.quoteTaskID == task.ID &&
		ts.quoteRevision == nil && ts.quoteTaskRevision == ts.quoteRevisionSerial &&
		len(ts.unresolvedQuoteRequests) == 0 && task.Request.QuotePlanVersion == e.quotePlanVersion(task.Tool.Name)
}

// Each prepared group gets its own playback receipt. Never include
// the introductory phrase in the readout timestamp.
func (e *Engine) playQuoteGroups(turn *Turn, parts []string) {
	turn.Scripted = true
	turn.AppendResponse(turn.Opening + turn.Readout)
	pipe := e.newSpeechPipe(turn, false)
	pipe.PushFixed(turn.Opening, false)
	for _, part := range parts {
		pipe.PushFixed(part, true)
	}
	pipe.Close()
}

// Reuse the existing independent coverage and total receipts. Start with
// the figure unless the caller asked for details first. In particular a
// request for a new total does not invite a second list of every premium.
func (e *Engine) prepareCurrentPrice(turn *Turn) bool {
	d := turn.quoteDelivery
	if d == nil || d.status != "pending" || !d.total.pending || d.total.owner != turn.ID ||
		d.revisedBreakdown || (d.coverageRequested && len(d.coverage) == 0) {
		return false
	}
	var q struct {
		rememberedQuoteOption
		Currency         string
		Compare, Default bool
		Selection        map[string]any
	}
	if json.Unmarshal(d.task.Result.Output, &q) != nil || q.Currency != "CNY" || q.Compare || q.Default ||
		q.Total == nil || math.Round(*q.Total*100)/100 != *q.Total ||
		len(q.Lines) == 0 {
		return false
	}
	var args struct{ Config map[string]any }
	if raw := d.task.Request.Arguments; len(raw) != 0 && json.Unmarshal(raw, &args) != nil {
		return false
	}
	aliases := e.quoteSchema().Aliases
	if !completePriceLines(q.Lines, q.Selection, aliases) {
		return false
	}
	for name, value := range args.Config {
		if tools.QuoteSelected(value) {
			if value != q.Selection[name] {
				return false
			}
		} else if _, exists := q.Selection[name]; exists {
			return false
		}
	}
	d.total.concise = true
	d.total.replayFirst = !d.coverageRequested
	// Preserve the requested selection when no narrower price instruction
	// overrides it. Use the actual lines, never the prior plan or ASR text.
	request := NormalizePhrase(turn.originalRequest())
	if !d.priceOnly && !d.coverageRequested && !strings.Contains(request, "总价") && !strings.Contains(request, "总保费") {
		var choices []rememberedQuoteLine
		for _, line := range q.Lines {
			if _, changed := args.Config[lineSelectionKey(line.Coverage, aliases)]; changed && line.Choice != "" {
				choices = append(choices, line)
			}
		}
		if len(choices) > 0 {
			d.coverage = coverageSummary(choices, nil)
		}
	}
	return true
}

// A service line can use an approved short label while the submitted
// selection uses the catalog key. Resolve labels only within this plan.
// Covering the same key twice cannot account for a missing premium.
func lineSelectionKey(name string, aliases map[string]string) string {
	if key := aliases[name]; key != "" {
		return key
	}
	return name
}

func completePriceLines(lines []rememberedQuoteLine, selection map[string]any, aliases map[string]string) bool {
	if len(lines) == 0 || len(lines) != len(selection) {
		return false
	}
	seen := make(map[string]bool, len(lines))
	for _, line := range lines {
		name := lineSelectionKey(line.Coverage, aliases)
		if name == "" || seen[name] || line.Premium == nil || *line.Premium < 0 {
			return false
		}
		switch v := selection[name].(type) {
		case bool:
			if !v {
				return false
			}
		case string:
			// Taxes are appended as bare monetary lines by the API.
			paidTax := name == "车船税" && v == "代缴" && line.Choice == ""
			if !tools.QuoteSelected(v) || (!paidTax && line.Choice != v) {
				return false
			}
		default:
			return false
		}
		seen[name] = true
	}
	return true
}
