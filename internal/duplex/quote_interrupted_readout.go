package duplex

import (
	"regexp"
	"strings"
)

// Permission to finish a report is distinct from a new quote request.
// Require the whole utterance, including an explicit request to speak.
var finishReadout = regexp.MustCompile(`^(?:好(?:的)?|行|嗯|那)?(?:请|麻烦)?(?:您|你)?(?:就|直接)?(?:继续|接着)?(?:报|说)(?:一下|下)?(?:总价|总保费|价格)?(?:吧|就行)$`)

// Only read back the unheard part of a verified, interrupted single-plan
// result. Do not advance delivery state here. A speculative reply can still
// be cancelled or revised, and only completed speech earns a receipt.
func (e *Engine) interruptedReadout(t *Turn) string {
	if !e.opts.Cfg.Duplex.QuoteInterruptionRecovery || t.QuoteResult || t.Scripted || t.questionPrefix != "" ||
		t.waitingTask != "" || t.waitingAnswerFor != nil || t.resumePoint != nil || t.combined != nil ||
		strings.ContainsAny(t.Transcript, "?？") || !finishReadout.MatchString(NormalizePhrase(t.Transcript)) {
		return ""
	}
	ts := e.tools
	if ts == nil || ts.quoteRevision != nil || len(ts.unresolvedQuoteRequests) > 0 || len(ts.tasks) > 0 ||
		len(ts.deliveries) > 0 || e.obligations.pending() || e.waitingAnswer != nil || e.hold != nil {
		return ""
	}
	d := e.currentQuoteDelivery()
	if !d.automaticContinuation() || d.total.owner == "" || !d.total.pending || d.total.heardBy != "" ||
		d.task == nil || d.task != ts.lastResult || d.task.Cancelled() || d.task.ID == "" ||
		(ts.quoteTaskID != "" && ts.quoteTaskID != d.task.ID) || ts.quoteTaskRevision != ts.quoteRevisionSerial {
		return ""
	}
	if cp := t.interruption; cp != nil && cp.ItemID != d.total.owner {
		return ""
	}
	task, queued := e.speechQuote()
	if queued || task != d.task || recoverableQuoteTotal(task) != d.total.amount {
		return ""
	}
	if quotePriceOnly.MatchString(t.Transcript) {
		return d.total.readout()
	}
	parts, _ := d.remainingQuoteParts()
	return strings.Join(parts, "")
}

// Match the whole instruction. A request to continue an explanation or
// a question about changing the quote must keep its normal answer.
func (e *Engine) awaitingPricePermission(text string) bool {
	ts := e.tools
	if ts == nil || !e.opts.Cfg.Duplex.QuoteInterruptionRecovery || !ts.quoteTaskSingleRevision ||
		ts.confirmedRevision == "" || ts.quoteTaskID == "" || !strings.Contains(text, "报") ||
		strings.ContainsAny(text, "?？") || !finishReadout.MatchString(NormalizePhrase(text)) ||
		e.waitingAnswer != nil || e.hold != nil || e.obligations.pending() {
		return false
	}
	task := e.currentQuoteTask()
	return task != nil && task.ID == ts.quoteTaskID
}
