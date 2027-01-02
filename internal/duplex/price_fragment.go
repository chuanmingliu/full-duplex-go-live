package duplex

import (
	"regexp"
	"strings"
	"time"

	"github.com/chuanmingliu/golive/internal/live"
)

// A second ASR final may complete a price request after the first fragment
// has already launched the saved-plan tool. Only join consecutive, price-only
// utterances. A named coverage, explanation or change needs its own turn.
var priceLead = regexp.MustCompile(`^(?:不是|那|我说|我是说|我问的是|请问)*(?:你们|咱们|我们|这个|这份)?(?:的)?(?:保险|车险)?(?:默认|最低|一年|一共|总共)?(?:的)?(?:报价|总价|总保费|保费|价格)(?:是|呢)?$`)

func (e *Engine) joinPriceFragment(text string) bool {
	tail := NormalizePhrase(text)
	// A default-plan request may differ from the current memory selection.
	if !initialPriceRequest.MatchString(tail) || strings.Contains(tail, "默认") ||
		e.lastCommitted == nil || e.speechEndAt.IsZero() || e.waitingAnswer != nil ||
		e.quoteFollowup != nil || e.obligations.pending() || e.hasQuotedSelection() {
		return false
	}
	ts := e.tools
	id := e.pendingQuoteID()
	r := ts.recent["quote_total"]
	if id == "" || r.id != id || r.args != "{}" || ts.quoteRevision != nil ||
		ts.quoteTaskRevision != ts.quoteRevisionSerial || len(ts.unresolvedQuoteRequests) != 0 ||
		(ts.quoteTaskID != "" && ts.quoteTaskID != id) {
		return false
	}
	_, version := e.memorySnapshot()
	if r.ver != version {
		return false
	}

	origin := ts.origins[id]
	if task := ts.tasks[id]; task == nil {
		if !e.hasQueuedQuoteResult(id) {
			return false
		}
		for _, d := range ts.deliveries {
			if d.task != nil && d.task.ID == id {
				origin = d.origin
				break
			}
		}
	} else if time.Since(r.at) >= repeatWindow || task.Request.QuotePlanVersion != e.quotePlanVersion(task.Tool.Name) || task.Request.QuoteBaseDefault != ts.quoteBaseDefault {
		return false
	}
	gap := e.speechEndAt.Sub(origin.speechEndAt)
	request := NormalizePhrase(origin.request)
	if origin.turnID != e.lastCommitted.ID || gap <= 0 || gap > 3*time.Second || !priceLead.MatchString(request) {
		return false
	}
	// A speculative turn or a pending speaker decision can hold another
	// checkpoint. Never consume a different interrupted answer.
	same := func(cp *live.InterruptionContext) bool {
		return cp == nil || (cp.ItemID == origin.turnID && NormalizePhrase(cp.Request) == request)
	}
	if !same(e.pendingInterruption) || (e.specTurn != nil && !same(e.specTurn.interruption)) ||
		(e.hold != nil && (!same(e.hold.interruption) || (e.hold.interruption == nil && e.assistantHasFloor()))) {
		return false
	}

	e.abandonSpeculation("price question completes the active request")
	turn := e.beginCallerTurn(text, false)
	turn.interruption = nil
	e.pendingInterruption = nil
	if e.hold != nil {
		e.hold.interruption = nil
	}
	turn.MarkTranscriptFinal()
	turn.MarkSpeechEnd(e.speechEndAt, e.speechEndMS, e.speechEndSilenceMS)
	e.commitTurn(turn)
	e.ensureUserRecorded(turn)
	e.noteCoalescedTask(id, turn)
	e.log.Info("quote: joined a split price question", "task", id, "turn", turn.ID, "origin_turn", origin.turnID)
	e.maybeDeliver()
	return true
}
