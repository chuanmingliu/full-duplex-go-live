package duplex

// A ready callback waits for an independent caller answer to leave the floor.
func (e *Engine) newerCallerAnswerPending(delivery taskDelivery) bool {
	turn := e.tracker.Current()
	if turn == nil || turn.Scripted || turn.Dead() || !e.gen.Valid(turn.Generation) || turn.ID == delivery.origin.turnID {
		return false
	}
	if state := delivery.coalesced; state != nil {
		for _, origin := range state.origins {
			if origin.turnID == turn.ID {
				return false
			}
		}
	}
	timing := turn.Timings()
	return turn.Transcript != "" && (turn.typedInput || !timing.SpeechEndAt.IsZero()) && timing.CompletedAt.IsZero()
}
