package duplex

import (
	"slices"
	"strings"

	"github.com/chuanmingliu/golive/internal/live"
)

// A follow-up can speak part of an older quote. Its turn is not itself
// the price callback, so match only a remaining span of the readout. Do
// not associate a general explanation merely because it mentions a plan.
func (e *Engine) readoutSource(cp live.InterruptionContext) *quoteDelivery {
	if !e.opts.Cfg.Duplex.QuoteInterruptionRecovery || e.tools == nil || e.tools.quoteDelivery == nil {
		return nil
	}
	rest := quotePlaybackText(cp.Segment + cp.Draft)
	if len([]rune(rest)) < 4 {
		return nil
	}
	d := e.tools.quoteDelivery
	for _, s := range d.sections {
		if s.Selected && !s.Complete && strings.Contains(quotePlaybackText(s.Text), rest) {
			return d
		}
	}
	return nil
}

// The delivery still owns the unpaid sections and can transfer their
// scope to a revised task. A free-form retry must never quote the old
// prices alongside the new proposal, even if interrupted again.
func (e *Engine) retireInactiveReadouts() {
	q := &e.obligations
	q.stack = slices.DeleteFunc(q.stack, func(o *speechObligation) bool {
		d := o.readout
		if d == nil || o.owner != nil {
			return false
		}
		return e.tools == nil || e.tools.quoteDelivery != d || e.tools.quoteRevision != nil ||
			d.status == "paused" || d.status == "cancelled" || d.status == "superseded" || d.status == "complete"
	})
}
