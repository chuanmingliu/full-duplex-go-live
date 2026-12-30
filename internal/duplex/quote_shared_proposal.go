package duplex

import (
	"encoding/json"
	"strings"

	"github.com/chuanmingliu/golive/internal/provider"
)

// Only the caller can supply a rider scope. Do not infer one from the
// assistant's sales pitch or look past a newer coverage question.
func (e *Engine) sharedRiderProposal(text string) string {
	if strings.ContainsAny(text, "?？") || !sharedMedicalRequest.MatchString(NormalizePhrase(text)) ||
		!e.confirmsQuoteRevisions() || !e.hasQuotedSelection() || !e.opts.Cfg.Duplex.QuoteInterruptionRecovery ||
		e.pendingInterruption != nil || e.waitingAnswer != nil || e.quoteFollowup != nil ||
		e.hold != nil || e.simFloor.active() || e.obligations.pending() || len(e.continuations) != 0 ||
		(e.specTurn != nil && e.specTurn.interruption != nil) {
		return ""
	}
	if !strings.Contains(text, "医保外用药") {
		var prior string
		for i := len(e.history) - 1; i >= 0; i-- {
			m := e.history[i]
			if m.Role == provider.RoleUser && m.Content != text {
				prior = m.Content
				break
			}
		}
		if !medicalOptionsQuestion.MatchString(NormalizePhrase(prior)) {
			return ""
		}
	}
	ts := e.tools
	if ts.quoteRevision != nil || len(ts.tasks) != 0 || len(ts.deliveries) != 0 || len(ts.unresolvedQuoteRequests) != 0 ||
		ts.lastResult == nil || ts.lastResult.ID == "" || ts.quoteTaskID != ts.lastResult.ID ||
		ts.quoteTaskRevision != ts.quoteRevisionSerial || ts.lastResult.Cancelled() || ts.lastResult.Tool.Name != "quote_total" ||
		ts.quoteDelivery == nil || ts.quoteDelivery.task != ts.lastResult || ts.quoteDelivery.total.pending {
		return ""
	}
	memory, _ := e.memorySnapshot()
	if !quoteResultMatchesMemory(ts.lastResult, memory) {
		return ""
	}
	changes := map[string]any{thirdPartyMedical: "共享保额", driverMedical: "共享保额", passengerMedical: "共享保额"}
	if stagedSharedReadback(NormalizePhrase(text), changes, e.quoteSchema().Options) == "" {
		return ""
	}
	args, _ := json.Marshal(map[string]any{"config": changes})
	return string(args)
}
