package duplex

import "strings"

// Price and coverage share the callback's lifetime, but have independent
// playback receipts. A follow-up may supply the price before the details.
type quoteTotalPlayback struct {
	amount      string
	owner       string
	heardBy     string
	pending     bool
	replayFirst bool
	concise     bool // a validated current plan with separate, fixed playback spans
}

func (p quoteTotalPlayback) readout() string {
	if p.concise {
		return "总保费是" + p.amount + "元。"
	}
	return "这份方案的总保费是" + p.amount + "元。"
}

func (e *Engine) noteTotalPlayback(d *quoteDelivery, turn *Turn, r PlaybackReport, truncated bool) {
	if d.status == "paused" || d.status == "cancelled" {
		return
	}
	total := &d.total
	text := r.SpokenText
	if truncated {
		text = r.completedText
	}
	owner := turn.ID == total.owner
	if owner && turn.ID == d.initialTurn && !total.concise {
		if truncated {
			// For a confirmed revision, retain only the new tool's lines. A
			// generated draft may be incomplete or refer to displaced amounts.
			if !d.revisedBreakdown {
				d.coverage = interruptedCoverage(d, turn)
			} else if !d.priceOnly && len(d.coverage) == 0 {
				// A late cut can replace a provisional natural completion.
				d.coverage = revisedBreakdown(quotedLines(d))
			}
		} else {
			// Only arm a continuation on an interruption. An uninterrupted
			// free-form callback decides how much detail the caller needs.
			d.coverage = nil
		}
	}
	// An explicit narrower request replaces only the unfinished details.
	priceOnly := !owner && len(d.coverage) > 0 && quotePriceOnly.MatchString(turn.Transcript)
	if priceOnly {
		d.priceOnly = true
		d.coverage = nil
	}
	changed := priceOnly || d.noteCoveragePlayed(turn.ID, text, truncated)
	var totalPlayed bool
	if owner && turn.Scripted && (total.concise || d.revisedBreakdown || turn.ID != d.initialTurn) {
		// A completed line premium may equal the total. Only the scripted
		// total announcement retires the price, whichever end it plays at.
		totalPlayed = strings.Contains(quotePlaybackText(text), quotePlaybackText(total.readout()))
	} else {
		totalPlayed = containsQuoteTotal(text, total.amount)
	}
	reason := "coverage_played"
	switch {
	case (total.heardBy == "" || total.heardBy == turn.ID) && totalPlayed:
		total.heardBy = turn.ID
		total.pending = false
		reason = "total_played"
	case truncated && (turn.ID == total.heardBy || owner && total.heardBy == ""):
		total.heardBy = ""
		total.pending = true
		// The partial span can guide ordering but never proves delivery.
		// A coverage-first request still keeps its original order.
		if owner && !d.coverageRequested && interruptedTotalPrefix(r.SpokenText) {
			total.replayFirst = true
		}
		reason = "total_interrupted"
	case truncated && owner:
		reason = "coverage_interrupted"
	case !truncated && owner:
		// An uninterrupted initial answer may intentionally omit the price.
		if turn.ID == d.initialTurn {
			total.pending = false
		}
	case !changed:
		return
	}
	if truncated && owner {
		d.interruptions++
	}
	if total.pending || d.coverageRemaining() != 0 {
		d.status = "interrupted"
	} else {
		d.status = "complete"
	}
	e.traceQuoteDelivery(d, turn.ID, reason)
}

// Only resume after higher-priority answers have actually finished playing.
func (e *Engine) maybeResumeQuoteTotal() {
	ts := e.tools
	if ts == nil || ts.quoteDelivery == nil {
		return
	}
	d := ts.quoteDelivery
	if (d.status != "interrupted" && d.status != "pending") || (!d.total.pending && d.coverageRemaining() == 0) || ts.quoteRevision != nil ||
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

	// Keep ownership through synthesis. A barge-in before the first frame
	// can cancel this turn without producing a playback receipt.
	turn := e.tracker.Begin("", false)
	turn.Scripted, turn.QuoteResult = true, true
	turn.quoteDelivery, turn.quoteDeliveryEpoch = d, d.epoch
	d.total.owner = turn.ID
	e.specTurn = nil
	e.commitTurn(turn)
	if details := d.coverageRemaining(); details > 0 {
		e.log.Info("tools: resuming interrupted quote coverage", "task", d.task.ID, "turn", turn.ID, "points", details)
	}
	if d.total.pending {
		e.log.Info("tools: resuming interrupted quote total", "task", d.task.ID, "turn", turn.ID)
	}
	e.speakRemainingQuote(turn, d)
}

// Identify a total in flight, without treating its incomplete digits as
// proof of the amount or copying them into the next response.
func interruptedTotalPrefix(spoken string) bool {
	prefix := strings.TrimRight(strings.TrimSpace(spoken), "0123456789０１２３４５６７８９一二两三四五六七八九零〇十百千万亿.．点,元块。")
	return !otherQuoteAmount(prefix) && quoteTotalPrefix.MatchString(strings.ReplaceAll(prefix, "一共", "1共"))
}

// Keep the readout timestamp on the total regardless of its position.
func (d *quoteDelivery) remainingQuoteParts() ([]string, int) {
	parts := d.unheardCoverage()
	if !d.total.pending {
		return parts, -1
	}
	if d.total.replayFirst {
		return append([]string{d.total.readout()}, parts...), 0
	}
	return append(parts, d.total.readout()), len(parts)
}

// Use the same clause boundaries on first delivery and after a cut. Only
// the server's completed playback spans retire choices or the total.
func (e *Engine) speakRemainingQuote(turn *Turn, d *quoteDelivery) {
	parts, price := d.remainingQuoteParts()
	turn.Readout = strings.Join(parts, "")
	turn.AppendResponse(turn.Opening + turn.Readout)
	pipe := e.newSpeechPipe(turn, false)
	pipe.PushFixed(turn.Opening, false)
	for i, part := range parts {
		// One playback span per point. A second cut retires only finished
		// clauses, and only the amount carries the price-readout timestamp.
		pipe.PushFixed(part, i == price)
	}
	pipe.Close()
}
