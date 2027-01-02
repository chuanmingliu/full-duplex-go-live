package crm

import (
	"math/rand/v2"
	"net/http"
	"time"
)

func randomQuoteReplyDelay() time.Duration {
	const minMS, maxMS = 3000, 10000
	return time.Duration(minMS+rand.IntN(maxMS-minMS+1)) * time.Millisecond
}

// Delay delivery after pricing releases its provider slot. A warmed revision
// still gives the caller a pending window; a batch gives them just one.
func (s *Service) writeQuoteReply(w http.ResponseWriter, r *http.Request, req QuoteRequest, result any, isDefault bool) error {
	_, need := result.(*Need)
	if s.quoteReplyDelay != nil && !isDefault && !need {
		delay := s.quoteReplyDelay()
		s.log.Info("crm: simulating quotation response latency", "call", req.Call, "memory_version", req.MemoryVersion,
			"comparison", len(req.Variants) > 0, "delay_ms", delay.Milliseconds())
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-r.Context().Done():
			return fail(http.StatusRequestTimeout, "quotation response canceled")
		case <-timer.C:
		}
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}
