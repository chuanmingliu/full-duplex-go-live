package duplex

import "strings"

// A standalone request to hear the result can arrive as a question when
// ASR treats 报 as 抱. Do not extend that exception to other homophones,
// status questions, changes, or a request for one particular tier.
func comparisonGoAhead(text string) bool {
	if !strings.ContainsAny(text, "？?") && finishReadout.MatchString(NormalizePhrase(text)) {
		return true
	}
	m := unclearStatusTail.FindStringSubmatch(strings.TrimSpace(text))
	return m != nil && (m[1] == "抱" || m[1] == "抱给" || m[1] == "报" || m[1] == "报给")
}

// Replay only the remaining sections of this call's validated comparison.
// This can run speculatively. Only noteQuotePlayback may retire a section.
func (e *Engine) interruptedComparison(t *Turn) string {
	if !e.opts.Cfg.Duplex.QuoteInterruptionRecovery || !e.confirmsQuoteRevisions() ||
		t.Scripted || t.QuoteResult || t.Readout != "" || t.Opening != "" || t.questionPrefix != "" ||
		t.waitingAnswerFor != nil || t.waitingTask != "" || t.resumePoint != nil || t.combined != nil ||
		!comparisonGoAhead(t.Transcript) {
		return ""
	}
	ts := e.tools
	d := ts.quoteDelivery
	if d == nil || !d.preparedComparison || d.task == nil || d.task != ts.lastResult ||
		d.initialTurn == "" || d.initialTurn != ts.lastResultTurn || d.interruptions == 0 ||
		(d.status != "interrupted" && d.status != "pending") ||
		ts.confirmedRevision == "" || ts.quoteTaskSingleRevision || ts.quoteTaskID == "" ||
		ts.latest["quote_total"] != "" || len(ts.tasks) != 0 || len(ts.deliveries) != 0 ||
		e.obligations.pending() || e.waitingAnswer != nil || e.hold != nil {
		return ""
	}
	if t.quoteDelivery != nil && (t.quoteDelivery != d || t.quoteDeliveryEpoch != d.epoch) {
		return ""
	}
	if cp := t.interruption; cp != nil && cp.ItemID != d.initialTurn {
		return ""
	}
	// speechQuote checks the current task, revision, pricing inputs, pending
	// edits and plan version without consuming any of the pending response.
	if task, queued := e.speechQuote(); queued || task != d.task {
		return ""
	}
	var text strings.Builder
	for _, section := range d.sections {
		if section.Selected && !section.Complete {
			text.WriteString(section.Text)
		}
	}
	if text.Len() != 0 {
		t.quoteDelivery, t.quoteDeliveryEpoch = d, d.epoch
	}
	return text.String()
}
