package duplex

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/chuanmingliu/golive/internal/tools"
)

// Capture intent before staging pauses the delivery and committing invalidates
// its memory version. Never transfer old selections, premiums or speech.
func (e *Engine) revisionNeedsBreakdown(pending *pendingQuoteRevision, turn *Turn, memory json.RawMessage) bool {
	if !e.opts.Cfg.Duplex.QuoteInterruptionRecovery || turn == nil || quotePriceOnly.MatchString(turn.Transcript) {
		return false
	}
	d := e.currentQuoteDelivery()
	if d == nil || d.status == "cancelled" || d.status == "superseded" || d.priceOnly {
		return false
	}
	if pending != nil {
		return pending.ResumeBreakdown && e.quoteRevisionCurrent(pending, memory)
	}
	if d.interruptions == 0 || (d.status != "interrupted" && d.status != "pending") {
		return false
	}
	if d.coverageRemaining() > 0 {
		return true
	}
	// A comparison or a price-only section is not an unfinished plan list.
	amount := recoverableQuoteTotal(d.task)
	if amount == "" {
		return false
	}
	for _, section := range d.sections {
		if !section.Selected || section.Complete {
			continue
		}
		// The prepared total is section one. Later groups can be fees or
		// taxes without any insurance keyword.
		if d.groupedDefault && section.ID > 1 {
			return true
		}
		if !strings.Contains(section.Text, "险") {
			continue
		}
		if coverageExplanation.MatchString(section.Text) || strings.Count(section.Text, "险") > 1 ||
			(strings.Contains(section.Text, "保费") && !containsQuoteTotal(section.Text, amount)) {
			return true
		}
	}
	return false
}

// Only the task actually submitted by this confirmation can inherit scope.
// Discarded drafts, comparisons and later unrelated quotes cannot claim it.
func (ts *toolState) bindRevisedBreakdown(p *pendingQuoteRevision, taskID string, turn *Turn) {
	if p == nil || !p.ResumeBreakdown || p.ID == "" || p.ID != ts.confirmedRevision || len(p.Configs) > 0 || turn == nil || quotePriceOnly.MatchString(turn.Transcript) {
		return
	}
	ts.readoutScope = quoteScopeRequestState{task: taskID, revisedBreakdown: true, announce: readyRequested(turn.Transcript)}
}

// Give each selected line its own playback receipt. The total is already
// owned separately. Do not compute any premiums from the difference.
func revisedBreakdown(lines []rememberedQuoteLine) []coveragePoint {
	points := make([]coveragePoint, 0, len(lines))
	for _, line := range lines {
		name, choice := strings.TrimSpace(line.Coverage), strings.TrimSpace(line.Choice)
		if choice == "投保" || choice == "是" {
			choice = ""
		}
		text := name + choice
		if line.Premium != nil && *line.Premium >= 0 {
			if choice != "" {
				text += "，保费"
			}
			text += quoteAmount(*line.Premium) + "元"
		}
		points = append(points, coveragePoint{text: text + "。"})
	}
	return points
}

// A later explicit instruction for the in-flight task takes precedence.
// Ordinary questions while waiting do not alter the original scope.
func (e *Engine) prepareQuoteCoverage(d *quoteDelivery, turn *Turn) {
	d.coverageRequested, d.priceOnly = e.quoteCoverageScope(turn)
	if scope := e.tools.readoutScope; scope.task != "" && scope.task == d.task.ID {
		d.priceOnly = scope.priceOnly || (scope.revisedBreakdown && d.priceOnly)
		d.coverageRequested = !d.priceOnly
		d.revisedBreakdown = scope.revisedBreakdown && d.coverageRequested
		if d.revisedBreakdown && scope.priceFirst {
			d.total.replayFirst = true
			d.total.concise = true
		}
	}
	if d.revisedBreakdown {
		d.coverage = revisedBreakdown(quotedLines(d))
	} else if d.coverageRequested {
		d.coverage = coverageSummary(quotedLines(d), nil)
	}
}

// An ordering request can be a suffix of the caller's confirmation.
var readySuffix = regexp.MustCompile(quoteReadyClause + "$")

func readyRequested(text string) bool {
	return readySuffix.MatchString(NormalizePhrase(text))
}

// Only a single priced replacement with an unfinished list takes this path.
// Keep configured openings. If the caller expressly requests notification,
// the standard ready announcement belongs here, never on the waiting turn.
func (e *Engine) playRevisedBreakdown(turn *Turn) bool {
	d := turn.quoteDelivery
	if d == nil || !d.revisedBreakdown || d.total.owner != turn.ID || len(d.coverage) == 0 || d.task.Cancelled() {
		return false
	}
	if turn.Opening == "" && e.tools.readoutScope.announce {
		turn.Opening = tools.DefaultQuotePosthook
	}
	turn.Scripted = true
	e.speakRemainingQuote(turn, d)
	return true
}

// A result that yielded to a newer answer must now close its own request.
// Use the fresh quote's remaining coverage and total, so a model cannot
// answer the intervening question a second time in place of the callback.
func (e *Engine) playDelayedRevision(turn *Turn, delivery taskDelivery) bool {
	ts, task, d := e.tools, delivery.task, turn.quoteDelivery
	if delivery.protectedCaller == "" || !ts.quoteTaskSingleRevision || ts.quoteTaskID != task.ID ||
		ts.quoteRevision != nil || len(ts.unresolvedQuoteRequests) != 0 || task.Cancelled() ||
		task.Request.QuotePlanVersion != e.quotePlanVersion("quote_total") {
		return false
	}
	// Only startQuoteDelivery arms a recoverable single-plan total. Respect
	// configured readouts and leave requests without usable detail to the model.
	if d == nil || d.task != task || d.status != "pending" || d.total.owner != turn.ID ||
		!d.total.pending || turn.Readout != "" || (d.coverageRequested && d.coverageRemaining() == 0) {
		return false
	}
	var result struct {
		Currency         string
		Compare, Default bool
	}
	if json.Unmarshal(task.Result.Output, &result) != nil || result.Currency != "CNY" || result.Compare || result.Default {
		return false
	}
	turn.Scripted = true
	e.speakRemainingQuote(turn, d)
	return true
}
