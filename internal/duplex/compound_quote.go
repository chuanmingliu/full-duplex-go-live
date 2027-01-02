package duplex

import (
	"encoding/json"
	"regexp"
	"slices"

	"github.com/chuanmingliu/golive/internal/provider"
)

// A final, affirmative request for one named liability tier can be submitted
// immediately. Leave corrections, comparisons and conditional amounts to
// the ordinary tool and confirmation policies.
var priceOneLimit = regexp.MustCompile(`^(?:请|麻烦)?(?:你|您)?(?:帮我|给我)?按(?:第三者责任险|三者险?)([0-9一二两三四五六七八九十百千]+万)(?:算(?:一下)?(?:保费|价格)|报价)(?:吧)?`)

// Only route an independent explanatory question on the fast path.
var explanatoryQuestion = regexp.MustCompile(`^(?:(?:刚才|顺便|请问|还有|另外|你说的|您说的))*(?:[^不别换改算报]{0,35}(?:是什么意思|是什么|指什么|指谁|有什么区别)|(?:什么是|为什么|怎么理解).+|(?:讲讲|解释一下|说说)[^不别换改算报]{1,35}的区别)$`)

var quoteRevisionClause = regexp.MustCompile(`取消|别算|不算|不要|不用|先别|改成|换成|换到|改为|等一下|等等|[0-9一二两三四五六七八九十百千]万`)

func quoteAndQuestion(text string) (string, bool) {
	normalized := NormalizePhrase(text)
	match := priceOneLimit.FindStringSubmatch(normalized)
	if match == nil {
		return "", false
	}
	rest := normalized[len(match[0]):]
	if rest != "" && (quoteRevisionClause.MatchString(rest) || !explanatoryQuestion.MatchString(rest)) {
		return "", false
	}
	return canonicalLiabilityAmount(match[1]), rest != ""
}

func (e *Engine) handleExplicitQuote(text string) bool {
	if e.clientMode() || e.tools == nil || e.hangingUp() || e.muted {
		return false
	}
	tool, ok := e.tools.byName["quote_total"]
	if !ok || !tool.Async {
		return false
	}
	if e.joinReadyQuoteWait(text) || e.joinPriceFragment(text) {
		return true
	}
	// Save an explicit edit before its first spoken words can be cut.
	if args := e.sharedRiderProposal(text); args != "" {
		e.stageSpokenProposal(text, args)
		return true
	}
	if args := e.limitProposal(text); args != "" {
		e.stageSpokenProposal(text, args)
		return true
	}
	tier, question := quoteAndQuestion(text)
	var choice map[string]any
	if e.confirmsQuoteRevisions() && e.hasQuotedSelection() {
		choice, _ = e.comparedLiabilityOption(text)
	}
	var args string
	repriceID := e.interruptedRepriceID(text)
	switch {
	case repriceID != "":
		raw, _ := json.Marshal(map[string]string{"revision_action": "confirm", "revision_id": repriceID})
		args = string(raw)
	case choice != nil:
		// Stage the exact variant before any readback can be interrupted.
		// A provider may acknowledge a choice without emitting a tool call.
		// The usual server dispatch still validates it and requires consent.
		raw, err := json.Marshal(map[string]any{"config": choice})
		if err != nil {
			return false
		}
		args = string(raw)
		e.requestedLiability = liabilityRequest{tiers: []string{choice["三者险"].(string)}}
	case tier != "" && slices.Contains(e.liabilityOptions(), tier):
		raw, _ := json.Marshal(map[string]any{"config": map[string]string{"三者险": tier}})
		args = string(raw)
	case e.canQuoteDefault(text):
		// The CRM resolves the current saved plan. No client-side selection
		// or hard-coded limit should override a prefetched quotation.
		args = "{}"
	default:
		// ASR can finalize the pricing clause and the question separately.
		// Bind the saved playback boundary to the next user turn. The ordinary
		// recovery prompt lets that caller change the subject or stop.
		if e.pendingInterruption == nil {
			e.pendingInterruption = e.quoteFollowup
		}
		e.quoteFollowup = nil
		return false
	}
	cp := e.pendingInterruption
	if cp == nil && e.specTurn != nil {
		cp = e.specTurn.interruption
	}
	if cp == nil && choice != nil {
		cp = e.quoteFollowup
	}
	e.quoteFollowup = nil
	e.abandonSpeculation("explicit quotation turn")
	turn := e.beginCallerTurn(text, false)
	if cp != nil {
		turn.interruption = cp
	}
	if tier == "" && choice == nil && repriceID == "" {
		e.log.Info("quote: routing first saved plan request", "turn", turn.ID)
		e.consumePriceInvitation(turn)
		cp = turn.interruption
	}
	turn.MarkTranscriptFinal()
	turn.MarkSpeechEnd(e.speechEndAt, e.speechEndMS, e.speechEndSilenceMS)
	e.commitTurn(turn)
	if cp == nil {
		cp = turn.interruption
	}
	e.ensureUserRecorded(turn)
	if question {
		e.waitingAnswer = &toolWaitingAnswer{caller: turn}
	} else if !turn.separateRecovery && choice == nil && repriceID == "" {
		e.quoteFollowup = cp
	}
	call := provider.ToolCall{ID: "quote_" + turn.ID, Name: tool.Name, Arguments: args}
	e.onServerCalls(backendJob{turn: turn, delegationID: delegationIDOf(turn)}, []provider.ToolCall{call})
	return true
}

// A final wait-only utterance can go directly to the queued result. Do
// not replace an unanswered turn, a speaker decision or a pending recovery.
func (e *Engine) joinReadyQuoteWait(text string) bool {
	ts := e.tools
	if len(ts.deliveries) == 0 || e.hold != nil || e.pendingInterruption != nil ||
		e.quoteFollowup != nil || e.waitingAnswer != nil || e.obligations.pending() ||
		(e.specTurn != nil && e.specTurn.interruption != nil) {
		return false
	}
	id := e.quoteWaitTask(text)
	if id == "" {
		id = e.repeatedTotalTask(text)
	}
	if id == "" || ts.tasks[id] != nil || ts.deliveries[0].task == nil || ts.deliveries[0].task.ID != id {
		return false
	}
	e.abandonSpeculation("caller is waiting for the ready quotation")
	turn := e.beginCallerTurn(text, false)
	turn.ackOnly = true
	turn.MarkTranscriptFinal()
	turn.MarkSpeechEnd(e.speechEndAt, e.speechEndMS, e.speechEndSilenceMS)
	e.commitTurn(turn)
	e.ensureUserRecorded(turn)
	e.noteCoalescedTask(id, turn)
	e.maybeDeliver()
	return true
}
