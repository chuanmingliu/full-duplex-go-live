package duplex

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/chuanmingliu/golive/internal/provider"
)

// Match the whole final utterance against the same narrow forms used by
// validatedQuotePrompt. A bare amount needs an active liability topic and
// a verified, distinct base. Never pull a tier out of a comparison.
func (e *Engine) limitProposal(text string) string {
	text = strings.TrimSpace(text)
	match := proposedLimit.FindStringSubmatch(text)
	extra := match == nil
	if extra {
		match = extraLimitRequest.FindStringSubmatch(text)
		if match == nil {
			return ""
		}
	}
	ts, r := e.tools, e.requestedLiability
	limit := canonicalLiabilityAmount(match[1])
	if !e.confirmsQuoteRevisions() || !e.hasQuotedSelection() || r.restricted || len(r.tiers) != 1 || r.tiers[0] != limit ||
		e.hold != nil || e.waitingAnswer != nil || e.quoteFollowup != nil || e.obligations.pending() || len(e.continuations) != 0 ||
		len(ts.tasks) != 0 || len(ts.deliveries) != 0 || ts.latest["quote_total"] != "" || e.simFloor.active() {
		return ""
	}
	// A shorthand follow-up ("also price ...") needs a preceding confirmed
	// single change. A remembered topic alone cannot identify its base.
	if extra && !strings.Contains(text, "三者") && (!ts.quoteTaskSingleRevision || ts.confirmedRevision == "") {
		return ""
	}
	task, queued := e.speechQuote()
	amount := recoverableQuoteTotal(task)
	if task == nil || queued || task.ID == "" || task.ID != ts.quoteTaskID || task != ts.lastResult || amount == "" {
		return ""
	}
	d := ts.quoteDelivery
	if d == nil || d.task != task || d.initialTurn == "" || d.initialTurn != ts.lastResultTurn || !e.opts.Cfg.Duplex.QuoteInterruptionRecovery {
		return ""
	}
	// Only this receipt's own readout may be paused by the proposal. Leave
	// unrelated recoveries and undispatched results to the scheduler.
	if e.specTurn != nil && !e.specTurn.Timings().FirstContentOut.IsZero() {
		return ""
	}
	if d.total.pending && (d.total.owner != d.initialTurn || d.total.amount != amount) {
		return ""
	}
	cp := e.pendingInterruption
	if e.specTurn != nil && e.specTurn.interruption != nil {
		if cp != nil && cp != e.specTurn.interruption {
			return ""
		}
		cp = e.specTurn.interruption
	}
	if cp != nil {
		if cp.ItemID != d.initialTurn || (d.status != "interrupted" && d.status != "queued" && d.status != "pending") {
			return ""
		}
	} else if d.status == "pending" {
		// While the callback is being synthesized no playback checkpoint may
		// exist yet. Its own armed price remains on this delivery across staging.
		if !extra || !ts.quoteTaskSingleRevision || ts.confirmedRevision == "" || ts.lastResultComplete ||
			!d.total.pending {
			return ""
		}
	} else if d.status != "complete" || !ts.lastResultComplete || ts.lastResultCut {
		return ""
	}
	patch := map[string]any{"三者险": limit}
	memory, _ := e.memorySnapshot()
	base := comparedLiabilityBase([]map[string]any{patch}, memory, e.liabilityOptions())
	var receipt struct {
		tierPriceOption
		Currency string
		Compare  bool
	}
	if base == nil || !quoteResultMatchesMemory(task, memory) || json.Unmarshal(task.Result.Output, &receipt) != nil ||
		receipt.Compare || receipt.Currency != "CNY" || receipt.Same || !validComparisonOption(receipt.tierPriceOption, base, "三者险", e.quoteSchema().Aliases) {
		return ""
	}
	args := map[string]any{"config": patch}
	if extra {
		// A second price is a hypothetical. It never replaces the chosen limit.
		args = map[string]any{"configs": []map[string]any{patch}}
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return ""
	}
	return string(raw)
}

// A proposal can only reach the staging part of the tool. There is no
// path to applyQuoteRevision or the executor even if validation later
// changes to allow immediate submission. Record the ordinary tool receipt
// so later turns still need the exact revision and fresh caller consent.
func (e *Engine) stageSpokenProposal(text, args string) {
	cp := e.pendingInterruption
	if cp == nil && e.specTurn != nil {
		cp = e.specTurn.interruption
	}
	e.abandonSpeculation("explicit quote proposal")
	t := e.beginCallerTurn(text, false)
	t.interruption = cp
	t.MarkTranscriptFinal()
	t.MarkSpeechEnd(e.speechEndAt, e.speechEndMS, e.speechEndSilenceMS)
	e.commitTurn(t)
	e.ensureUserRecorded(t)
	call := provider.ToolCall{ID: "quote_" + t.ID, Name: "quote_total", Arguments: args}
	_, reply := e.prepareQuoteRevision(t, e.normalizeQuoteCall(call))
	if reply == "" {
		reply = revisionReply("information_only", clarifyQuoteReply, nil)
	}
	e.tools.calls++
	e.continueWith(&pendingResponse{
		delegationID: delegationIDOf(t), turn: t, createdAt: time.Now(), server: true,
		calls: []provider.ToolCall{call}, outputs: map[string]string{call.ID: reply},
	})
}
