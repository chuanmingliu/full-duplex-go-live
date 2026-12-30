package duplex

import "strings"

// A dequeued stage has already recorded its tool output and started a
// different speech turn. Bind only deterministic, validated readbacks to
// the revision. A model response might contain other unfinished answers.
type stageReadback struct {
	turnID                   string
	revision                 int
	request, prompt, receipt string
}

func (e *Engine) bindStageReadback(p *pendingResponse, turn *Turn) {
	if turn.quotePrompt == "" || !p.server || p.asyncSubmitted || p.generatedAck || p.scripted != "" || p.scriptedTask != "" ||
		!e.confirmsQuoteRevisions() || len(p.calls) != 1 || p.calls[0].Name != "quote_total" {
		return
	}
	rev := e.tools.quoteRevision
	if rev == nil || rev.TurnID != p.turn.ID || rev.TurnID != turn.continuationOrigin.turnID ||
		rev.NeedsMedical || rev.ResumeBreakdown || len(rev.Config) == 0 || len(rev.Configs) != 0 ||
		p.turn.Transcript == "" || p.turn.Transcript != turn.originRequest || p.turn.questionPrefix != "" ||
		p.turn.resumePoint != nil || p.turn.combined != nil || strings.ContainsAny(turn.originRequest, "?？") {
		return
	}
	receipt := p.outputs[p.calls[0].ID]
	if receipt != revisionReply("awaiting_confirmation", quoteRevisionSaved, rev) ||
		e.splitEditReadback(turn.originRequest, rev) == "" {
		return
	}
	rev.readback = &stageReadback{turnID: turn.ID, revision: turn.Revision, request: turn.originRequest, prompt: turn.quotePrompt, receipt: receipt}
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
		r := rev.readback
		ts := e.tools
		if r == nil || cp.ItemID != r.turnID || cp.Revision != r.revision || cp.Request != r.request ||
			r.receipt != revisionReply("awaiting_confirmation", quoteRevisionSaved, rev) ||
			!ts.quoteTaskSingleRevision || ts.quoteTaskID == "" || ts.quoteTaskRevision != ts.quoteRevisionSerial ||
			strings.ContainsAny(t.Transcript, "?？") || cp.Completed+cp.Segment == "" ||
			!strings.HasPrefix(r.prompt, cp.Completed+cp.Segment+cp.Draft) {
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
