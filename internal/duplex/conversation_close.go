package duplex

import (
	"regexp"
	"strings"
)

// Treat a close as a two-sided exchange. A request to pause, a negation,
// or another question in the same utterance keeps the caller's work alive.
var callerLeaving = regexp.MustCompile(`(?:这会儿?|现在|我在|我先|我还在|我正|我|有点)(?:正|有点|在)?忙|不方便(?:说|接|聊)|` +
	`(?:先|就)(?:这样|(?:说|聊)?到这[儿里]?)(?:吧|了)?$|(?:再见|拜拜|回头再聊|先挂了|goodbye|bye|ihavetogo|imgonnago|imbusy)$`)
var callerStillEngaged = regexp.MustCompile(`不忙|没在忙|忙完|别挂|不要挂|不挂|不说再见|不用挂|等一下|稍等|等等|等会|先等|暂停|继续|接着|` +
	`先(?:说|讲|报)(?:价格|一下|结论|结果|保费|总价)|先问|告诉我|多少|怎么|什么|吗|别急|notbusy|dontgo|donthangup|wait|holdon|continue`)
var closingReply = regexp.MustCompile(`(?:不再?(?:打扰|耽误)[您你]?了|[您你]先忙|再见|拜拜|(?:回头|改天|下次|有空|晚点)再(?:聊|联系)[您你]?|goodbye|bye|illletyougo)(?:啊|哦|啦|吧|哈)?$`)

// Only an unambiguous final can abandon prior work. Ignore ASR question
// punctuation on a leading interjection, never on the actual request.
var busyLead = regexp.MustCompile(`^(?:[啊哎嗯喂诶呀哦唉]+[，,？?。！! ]*)+`)
var busyFarewell = regexp.MustCompile(`^(?:行|好的?|不好意思|那个|算了)*(?:(?:我)?(?:这会儿?|现在|这边|今天)?(?:我)?(?:正|有点|在|比较|还在)?忙(?:着|呢|啊)?)+(?:(?:等会儿?|一会儿?|回头|下次|晚点|改天|有空)?再(?:跟[您你]|和[您你])?(?:说|聊|讲|联系)|先这样|先挂了|不说了|先不聊了|再见|拜拜)?(?:吧|好[了的]?|啊|了|哈)*$`)

func busyDismissal(text string) bool {
	body := busyLead.ReplaceAllString(strings.TrimSpace(text), "")
	if strings.ContainsAny(body, "?？") {
		return false
	}
	return busyFarewell.MatchString(NormalizePhrase(body))
}

// A caller returning immediately after a sign-off may only repeat a
// fragment to regain the floor. Ask once for a complete question. Do not
// interpret this as consent, or guess from the superseded conversation.
var repeatedLead = regexp.MustCompile(`^[哎诶喂啊嗯]+([\p{Han}]{4,8})$`)
var actionableFragment = regexp.MustCompile(`别|不|再见|好|忙|停|等|问|说|报|算|改|加|买|要|继续|可以|取消|确定|多少|什么|如何|怎么|[吗呢么万千百元]`)

func needsClarificationAfterClose(previous, turn *Turn) bool {
	if previous == nil || !previous.busyClose || turn.Scripted || turn.interruption != nil ||
		strings.ContainsAny(turn.Transcript, "?？") {
		return false
	}
	m := repeatedLead.FindStringSubmatch(NormalizePhrase(turn.Transcript))
	if m == nil || actionableFragment.MatchString(m[1]) {
		return false
	}
	r := []rune(m[1])
	return len(r)%2 == 0 && string(r[:len(r)/2]) == string(r[len(r)/2:])
}

func acceptedClose(turn *Turn, spoken string) bool {
	if !turn.Committed() || turn.Scripted || turn.Transcript == "" || !closingReply.MatchString(NormalizePhrase(spoken)) {
		return false
	}
	caller := NormalizePhrase(turn.Transcript)
	return callerLeaving.MatchString(caller) && !callerStillEngaged.MatchString(caller) && !strings.ContainsAny(turn.Transcript, "?？")
}

// A wake can overtake a completion on the engine loop. Reserve the floor
// before a question or farewell receipt has been processed, too. A reply
// is not a caller pause cue: recognition, endpointing and silence rules
// must remain active, including for a short yes or no.
func (e *Engine) deferredSpeechBlocked() bool {
	if e.awaitingReply {
		return true
	}
	e.playbackMu.Lock()
	defer e.playbackMu.Unlock()
	for _, receipt := range e.playbackPending {
		r := receipt.report
		if receipt.truncated || r.TotalMS == 0 {
			continue
		}
		if turn := r.validTurn(); turn != nil && e.tracker.IsCurrent(turn) && (acceptedClose(turn, r.SpokenText) || e.asksForReply(turn, r.SpokenText)) {
			return true
		}
	}
	return false
}

// Called only for natural playback of the current turn. Use the words
// actually played, never a draft or a speculative recognition. Existing
// hangup rules remain solely responsible for disconnecting the line.
func (e *Engine) retireAfterClose(turn *Turn, spoken string) {
	if !acceptedClose(turn, spoken) {
		return
	}
	e.retirePendingSpeech(turn)
}

func (e *Engine) retirePendingSpeech(turn *Turn) {
	e.log.Info("turn: retiring pending speech after accepted close", "turn", turn.ID, "depth", len(e.obligations.stack))
	e.obligations.stack = nil
	e.pendingInterruption = nil
	e.waitingAnswer = nil
	e.quoteFollowup = nil
	ts := e.tools
	if ts == nil {
		return
	}
	// Revoke the readout's receipt epoch so a delayed truncation cannot
	// re-arm the price. Keep the priced plan available to fresh questions.
	if d := ts.quoteDelivery; d != nil && d.status != "complete" && d.status != "superseded" && d.status != "cancelled" {
		d.epoch++
		d.status = "cancelled"
		e.traceQuoteDelivery(d, turn.ID, "accepted_close")
	}
	// An explicit new request may immediately ask for the same result.
	delete(ts.recent, "quote_total")
	e.dropPendingTools()
	// Keep function history and client-owned continuations intact. No
	// deferred server continuation may open another turn for this work.
	kept := e.continuations[:0]
	for _, p := range e.continuations {
		if p.server {
			e.recordContinuation(p)
			continue
		}
		kept = append(kept, p)
	}
	clear(e.continuations[len(kept):])
	e.continuations = kept
}
