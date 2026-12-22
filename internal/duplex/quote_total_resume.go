package duplex

// The callback owns the total until a playback receipt proves delivery.
// A later answer can supply it too. Never resubmit a pricing task to say it.
type quoteTotalPlayback struct {
	amount  string
	owner   string
	heardBy string
	pending bool
}

func (e *Engine) noteTotalPlayback(d *quoteDelivery, turn *Turn, r PlaybackReport, truncated bool) {
	total := &d.total
	if d.status == "paused" || d.status == "cancelled" {
		return
	}
	text := r.SpokenText
	if truncated {
		text = r.completedText
	}
	if total.heardBy != "" && total.heardBy != turn.ID {
		return
	}
	if containsQuoteTotal(text, total.amount) {
		total.heardBy = turn.ID
		total.pending = false
		d.status = "complete"
		e.traceQuoteDelivery(d, turn.ID, "total_played")
		return
	}
	if !truncated && turn.ID == total.owner {
		// A natural answer without a price is not an interrupted callback.
		total.pending = false
		return
	}
	if truncated && (turn.ID == total.owner || turn.ID == total.heardBy) {
		total.heardBy = ""
		total.pending = true
		d.status = "interrupted"
		d.interruptions++
		e.traceQuoteDelivery(d, turn.ID, "total_interrupted")
	}
}

// Called after pending caller answers, interrupted explanations, and tool
// continuations. An idle pipe by itself is not proof the follow-up played.
func (e *Engine) maybeResumeQuoteTotal() {
	ts := e.tools
	if ts == nil || ts.quoteDelivery == nil || !ts.quoteDelivery.total.pending {
		return
	}
	d := ts.quoteDelivery
	if (d.status != "interrupted" && d.status != "pending") || ts.quoteRevision != nil ||
		d.task.Cancelled() || (ts.quoteTaskID != "" && (ts.quoteTaskID != d.task.ID || ts.quoteTaskRevision != ts.quoteRevisionSerial)) {
		return
	}
	if e.ctx == nil || e.ctx.Err() != nil || e.userOpen || e.awaitingFinal() || e.hold != nil || e.muted || e.hangingUp() || e.liveSpeculation() != nil || e.assistantHasFloor() {
		return
	}
	current := e.tracker.Current()
	if current == nil || current.ID == d.total.owner || !current.Timings().CompletedNaturally {
		return
	}
	if e.currentQuoteDelivery() != d || d.status == "superseded" {
		return
	}

	// Keep the obligation until the receipt. Another barge-in (including one
	// during synthesis) may cancel this turn before its first frame.
	turn := e.tracker.Begin("", false)
	turn.Scripted, turn.QuoteResult = true, true
	turn.Readout = "这份方案的总保费是" + d.total.amount + "元。"
	turn.quoteDelivery, turn.quoteDeliveryEpoch = d, d.epoch
	d.total.owner = turn.ID
	e.specTurn = nil
	e.commitTurn(turn)
	e.log.Info("tools: resuming interrupted quote total", "task", d.task.ID, "turn", turn.ID)
	turn.AppendResponse(turn.Readout)
	pipe := e.newSpeechPipe(turn, true)
	pipe.PushFixed(turn.Readout, true)
	pipe.Close()
}
