package duplex

import (
	"strings"

	"github.com/chuanmingliu/golive/internal/live"
)

// A dequeued stage has already recorded its tool output and started a
// different speech turn. Single edits require a deterministic readback.
// Comparisons retain their playback owner to verify what was said later.
type stageReadback struct {
	comparison               *Turn // actual playback owner, retained only while its revision is pending
	serial                   int
	turnID                   string
	revision                 int
	request, prompt, receipt string
}

func (e *Engine) bindStageReadback(p *pendingResponse, turn *Turn) {
	if !p.server || p.asyncSubmitted || p.generatedAck || p.scripted != "" || p.scriptedTask != "" ||
		!e.confirmsQuoteRevisions() || len(p.calls) != 1 || p.calls[0].Name != "quote_total" {
		return
	}
	rev := e.tools.quoteRevision
	if rev == nil || rev.TurnID != p.turn.ID || rev.TurnID != turn.continuationOrigin.turnID ||
		rev.NeedsMedical || rev.ResumeBreakdown ||
		p.turn.Transcript == "" || p.turn.Transcript != turn.originRequest || p.turn.questionPrefix != "" ||
		p.turn.resumePoint != nil || p.turn.combined != nil {
		return
	}
	receipt := p.outputs[p.calls[0].ID]
	if receipt != revisionReply("awaiting_confirmation", quoteRevisionSaved, rev) {
		return
	}
	r := &stageReadback{turnID: turn.ID, revision: turn.Revision, request: turn.originRequest, prompt: turn.quotePrompt, receipt: receipt, serial: e.tools.quoteRevisionSerial}
	if len(rev.Configs) == 2 && len(rev.Config) == 0 {
		// A comparison may be read back by the model. Binding it is not
		// evidence it played or that its wording matches the caller's scope.
		r.comparison = turn
	} else if turn.quotePrompt == "" || len(rev.Config) == 0 || len(rev.Configs) != 0 ||
		strings.ContainsAny(turn.originRequest, "?？") || e.splitEditReadback(turn.originRequest, rev) == "" {
		return
	}
	rev.readback = r
}

func (rev *pendingQuoteRevision) matchesStageReadback(cp *live.InterruptionContext) bool {
	r := rev.readback
	return r != nil && cp != nil && cp.ItemID == r.turnID && cp.Revision == r.revision &&
		cp.Request == r.request && cp.Completed+cp.Segment != "" &&
		strings.HasPrefix(r.prompt, cp.Completed+cp.Segment+cp.Draft) &&
		r.receipt == revisionReply("awaiting_confirmation", quoteRevisionSaved, rev)
}

// A final imperative can follow a complete comparison readback or interrupt
// a staged edit. Only identify the revision here. Normal server submission
// validates it again and owns both the selection and the recovery receipt.
func (e *Engine) interruptedRepriceID(text string) string {
	ts := e.tools
	if !e.confirmsQuoteRevisions() || ts.quoteRevision == nil || !e.managesObligations() ||
		!e.opts.Cfg.Duplex.QuoteInterruptionRecovery ||
		strings.ContainsAny(text, "?？") ||
		e.hold != nil || e.simFloor.active() || e.waitingAnswer != nil || e.quoteFollowup != nil ||
		len(ts.unresolvedQuoteRequests) != 0 || len(ts.tasks) != 0 || len(ts.deliveries) != 0 {
		return ""
	}
	cp := e.pendingInterruption
	if spec := e.specTurn; spec != nil {
		if (spec.interruption != nil && spec.interruption != cp) || !spec.Timings().FirstContentOut.IsZero() {
			return ""
		}
	}
	rev := ts.quoteRevision
	if rev.ID == "" || rev.ID == ts.confirmedRevision || rev.NeedsMedical || rev.ResumeBreakdown ||
		rev.readback == nil || rev.readback.serial != ts.quoteRevisionSerial ||
		e.lastCommitted == nil || e.lastCommitted.ID != rev.TurnID ||
		e.lastCommitted.Transcript != rev.readback.request || e.lastCommitted.questionPrefix != "" {
		return ""
	}
	memory, _ := e.memorySnapshot()
	if !e.quoteRevisionCurrent(rev, memory) {
		return ""
	}
	if len(rev.Configs) != 0 {
		return e.countedComparisonID(text, rev)
	}
	if len(rev.Config) == 0 || len(rev.Selection) == 0 || !strings.Contains(text, "总") ||
		!repriceOnly.MatchString(NormalizePhrase(text)) || !rev.matchesStageReadback(cp) {
		return ""
	}
	// Hypotheticals can also produce a readback. Require the original
	// request to name the selected changes, with no other edits implied.
	options := e.quoteSchema().Options
	if namedLimitReadback(cp.Request, rev.Config, options) != "" {
		return rev.ID
	}
	// A rider readback may include an earlier change to its parent.
	// Do not confirm that additional change on a rider-only request.
	if _, previous := rev.Config["三者险"]; previous ||
		stagedSharedReadback(NormalizePhrase(cp.Request), rev.Config, options) == "" {
		return ""
	}
	return rev.ID
}

// A caller may interrupt the readback of a staged edit with a request to
// reprice it. Once the server has submitted that exact revision, neither
// the interrupted edit nor the old "anything else?" continuation is still
// outstanding. Keep the tool receipt in history. This never grants consent.
func (e *Engine) retireConfirmedStage(t *Turn, rev *pendingQuoteRevision) {
	if rev == nil || rev.ID == "" || e.tools.confirmedRevision != rev.ID ||
		e.tools.quoteRevision != nil || rev.NeedsMedical || rev.ResumeBreakdown ||
		len(rev.Config) == 0 || len(rev.Configs) != 0 ||
		t == nil || !t.Committed() || !e.tracker.IsCurrent(t) ||
		t.questionPrefix != "" || strings.ContainsAny(t.Transcript, "?？") || !repriceOnly.MatchString(NormalizePhrase(t.Transcript)) {
		return
	}
	cp := t.interruption
	if cp != nil && cp.ItemID != rev.TurnID {
		ts := e.tools
		if !rev.matchesStageReadback(cp) || !ts.quoteTaskSingleRevision ||
			ts.quoteTaskID == "" || ts.quoteTaskRevision != ts.quoteRevisionSerial {
			return
		}
		e.retireStageSpeech(t)
		return
	}
	if len(e.continuations) == 0 {
		return
	}
	p := e.continuations[0]
	if !p.server || p.asyncSubmitted || p.scripted != "" || p.generatedAck || p.scriptedTask != "" ||
		p.turn == nil || p.turn.ID != rev.TurnID ||
		p.turn.questionPrefix != "" || p.turn.resumePoint != nil ||
		len(p.calls) != 1 || p.calls[0].Name != "quote_total" ||
		p.outputs[p.calls[0].ID] != revisionReply("awaiting_confirmation", quoteRevisionSaved, rev) ||
		strings.ContainsAny(p.turn.Transcript, "?？") || e.splitEditReadback(p.turn.Transcript, rev) == "" {
		return
	}
	if cp == nil {
		// There is no cut receipt when a new user turn arrives before
		// the staged readback begins. Retire only that unsent function
		// result, never the older explanation which delayed its speech.
		ts := e.tools
		if ts.quoteTaskID == "" || !ts.quoteTaskSingleRevision || ts.quoteTaskRevision != ts.quoteRevisionSerial ||
			!p.turn.Committed() || p.turn.combined != nil || p.turn.waitingAnswerFor != nil || len(p.coalescedCalls) != 0 {
			return
		}
		p.turn.mu.Lock()
		started := p.turn.Response != ""
		p.turn.mu.Unlock()
		if started {
			return
		}
	} else if p.turn.ID != cp.ItemID || p.turn.Revision != cp.Revision || p.turn.Transcript != cp.Request || !e.retireStageSpeech(t) {
		return
	}
	e.recordContinuation(p)
	e.continuations[0] = nil
	e.continuations = e.continuations[1:]
}

func (e *Engine) retireStageSpeech(t *Turn) bool {
	cp := t.interruption
	for i, o := range e.obligations.stack {
		if o.owner != nil || o.checkpoint != *cp || o.interruptedBy != t.ID || o.interruptedByRevision != t.Revision {
			continue
		}
		q := &e.obligations
		q.stack = append(q.stack[:i], q.stack[i+1:]...)
		e.log.Info("quote: submitted revision closes interrupted edit", "turn", t.ID, "source", cp.ItemID)
		return true
	}
	return false
}
