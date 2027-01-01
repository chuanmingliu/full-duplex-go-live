package duplex

import (
	"encoding/json"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/chuanmingliu/golive/internal/segment"
)

// Capture on the engine loop before cancelling the owner. A synthesis or
// truncation callback may arrive after the follow-up request has started.
func (e *Engine) captureInterruption() {
	if checkpoint := e.interruptionSnapshot(); checkpoint != nil {
		e.pendingInterruption = checkpoint
	}
}

func (e *Engine) interruptionSnapshot() *live.InterruptionContext {
	if !e.opts.Cfg.Duplex.InterruptionRecovery {
		return nil
	}
	turn, completed, cutting := e.player.interruptionBoundary()
	if turn == nil {
		turn = e.tracker.Current() // interrupted during inference, before playback
		if turn == nil || !turn.Timings().CompletedAt.IsZero() {
			return nil
		}
	}
	if turn.ackOnly || !turn.Committed() || IsBackchannel(turn.ID) || turn.Dead() {
		return nil
	}
	request := turn.questionPrefix + turn.originalRequest()
	if e.closedQuoteAck(turn, request) {
		return nil
	}
	turn.mu.Lock()
	draft := turn.streamingDraft
	if draft == "" {
		draft = turn.Response
	}
	turn.mu.Unlock()
	// A courtesy invitation following a simple acknowledgment is not a
	// question the caller asked. A real unfinished answer keeps its owner.
	if turn.resumePoint == nil && e.quoteConversation() && courtesyInvitation(request, draft) {
		return nil
	}
	if completed == "" && cutting == "" && draft == "" {
		// Preserve spoken-answer requests even before generation starts. A
		// tool continuation's origin is not a second caller instruction.
		direct := turn.Transcript != "" && (unansweredInstruction(request) || unpunctuatedQuestion.MatchString(request))
		if e.managesObligations() && request != "" && (turn.resumePoint != nil || unansweredRequest(request) || direct) {
			return &live.InterruptionContext{ItemID: turn.ID, Revision: turn.Revision, Request: excerpt(request, 256, false)}
		}
		// Inference had not produced any answer yet. The caller is adding to
		// an unanswered request; normal history already joins those words.
		return nil
	}
	// A caller can take the floor after the last word but before the
	// final playback receipt. A retry still needs its owner settled at commit.
	if turn.resumePoint == nil && cutting == "" && turn.answerPlayed(completed) {
		return nil
	}
	if e.redundantExplanationTail(turn, completed, cutting) {
		return nil
	}
	// TTS removes Markdown and whitespace between segments. Match the final
	// cut segment in spoken form. If the draft cannot be aligned, history and
	// the caller's request are sufficient to regenerate the missing point.
	draft = remainingDraft(draft, strings.TrimPrefix(completed, turn.Opened), cutting)
	return &live.InterruptionContext{
		ItemID: turn.ID, Revision: turn.Revision, Request: excerpt(request, 256, false),
		Completed: excerpt(completed, 320, true), Segment: excerpt(cutting, 192, false),
		Draft: excerpt(draft, 256, false),
	}
}

// A matching prefix alone is insufficient while more text can arrive.
// Require the full completed response, ignoring only speech formatting.
func (t *Turn) answerPlayed(completed string) bool {
	if completed == "" {
		return false
	}
	t.mu.Lock()
	final, response, opener := t.finalAnswer, t.Response, t.Opened
	t.mu.Unlock()
	if !final || progressClause.MatchString(response) {
		return false
	}
	body := NormalizePhrase(response)
	return body != "" && !bareReply.MatchString(body) && !neutralFiller.MatchString(body) && !holdingReply.MatchString(body) &&
		body == NormalizePhrase(strings.TrimPrefix(completed, opener))
}

func (t *Turn) originalRequest() string {
	if t == nil {
		return ""
	}
	if t.Transcript != "" {
		return t.Transcript
	}
	return t.originRequest
}

func remainingDraft(raw, completed, cutting string) string {
	draft := segment.Normalize(raw)
	if completed != "" {
		// Segment boundaries can also consume spaces. Match the normalized
		// prefix incrementally so English word boundaries in the tail survive.
		var ok bool
		if draft, ok = afterSpoken(draft, completed); !ok {
			return ""
		}
	}
	if cutting != "" {
		rest, ok := afterSpoken(draft, cutting)
		if !ok {
			return ""
		}
		return rest
	}
	return draft
}

func afterSpoken(text, prefix string) (string, bool) {
	for _, r := range prefix {
		if unicode.IsSpace(r) {
			continue
		}
		text = strings.TrimLeftFunc(text, unicode.IsSpace)
		first, n := utf8.DecodeRuneInString(text)
		if n == 0 || first != r {
			return "", false
		}
		text = text[n:]
	}
	return strings.TrimSpace(text), true
}

func (p *Player) interruptionBoundary() (*Turn, string, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.owner == nil || p.drainingTurn != "" {
		return nil, "", ""
	}
	completed, partial := p.playbackBoundaryLocked(p.heardMSLocked())
	return p.owner, completed, partial
}

// Only fully played spans prove that the caller heard an entire amount.
// The estimated in-flight prefix remains useful for conversation history.
func (p *Player) playbackBoundaryLocked(at float64) (string, string) {
	var completed strings.Builder
	for _, span := range p.spoken {
		if !span.heardBy(at) {
			return completed.String(), span.text
		}
		completed.WriteString(span.text)
	}
	if p.pendingText != "" && p.pendingSpanLocked().tailPlayed(at) {
		return completed.String() + p.pendingText, ""
	}
	return completed.String(), p.pendingText
}

func excerpt(s string, limit int, tail bool) string {
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	if tail {
		return "…" + string(r[len(r)-limit:])
	}
	return string(r[:limit]) + "…"
}

// Speculative revisions may read the same checkpoint. Only a committed user
// turn takes ownership. Tool completions and interjections never consume it.
func (e *Engine) bindInterruption(t *Turn) {
	if t.Transcript != "" && t.interruption == nil {
		t.interruption = e.pendingInterruption
	}
	if t.Transcript != "" && e.managesObligations() && (e.ownsObligation(t.interruption) || e.obligations.pending()) {
		t.separateRecovery = true
	}
}

// Only a named playback item can be deduplicated and retired by the
// recovery queue. Unowned context stays with the inline reply.
func (e *Engine) ownsObligation(cp *live.InterruptionContext) bool {
	// The dedicated result path owns interrupted readouts. A second,
	// free-form generation could duplicate the callback or change its price.
	if cp == nil || cp.ItemID == "" || cp.Request == "" || onlyInvitationRemains(cp) {
		return false
	}
	// A delivery instruction is saved on the in-flight task. Its acknowledgment
	// is disposable; replaying it later would promise an already returned result.
	if e.opts.Cfg.Duplex.QuoteInterruptionRecovery && e.pendingQuoteID() != "" && quoteDirection(cp.Request) != "" {
		return false
	}
	return e.tools == nil || e.tools.lastResultTurn != cp.ItemID
}

// Speaker attribution can still be pending when ASR supplies enough words
// to start a new turn. Save the outgoing owner before Begin replaces it.
// A swallowed acknowledgement drops this provisional snapshot with the hold.
func (e *Engine) beginCallerTurn(text string, speculative bool) *Turn {
	h := e.hold
	if h != nil && !h.kept && h.interruption == nil && e.opts.Cfg.Duplex.InterruptionRecovery &&
		e.policy() != "queue" && e.assistantHasFloor() {
		h.interruption = e.interruptionSnapshot()
	}
	t := e.tracker.Begin(text, speculative)
	if h != nil && e.pendingInterruption == nil {
		t.interruption = h.interruption
	}
	return t
}

func appendCallerTurn(msgs []provider.Message, t *Turn) []provider.Message {
	msgs = appendUserMessage(msgs, t.Transcript)
	if t.interruption != nil && strings.TrimSpace(t.Transcript) != "" {
		data, _ := json.Marshal(t.interruption)
		msgs[len(msgs)-1].PlaybackContext = string(data)
	}
	return msgs
}

const recoveryPrefix = "Interrupted reply (playback data): "
const recoverySuffix = "\nCaller:\n"

// Only the turn that took the floor gets a resumption instruction. An older
// checkpoint in history is evidence about that exchange, not a new obligation.
const followupRecoveryInstruction = "For this interrupted turn, answer a related follow-up directly in one short sentence first. Then, in the same spoken reply, continue the original answer from the next unfinished point. Use the idea in generated_continuation as your next sentence, completing it naturally if cut off. If no draft is available, finish any unanswered part of the original request. Skip points already delivered or covered by your answer. If the caller stops, changes topic, corrects the premise, or asks for only the follow-up, honor that instead."

func messageChars(m provider.Message) int {
	n := len([]rune(m.Content))
	if m.PlaybackContext != "" {
		n += len([]rune(m.PlaybackContext)) + len(recoveryPrefix) + len(recoverySuffix)
	}
	return n
}

// Expand private metadata only in the backend request copy. Context remains
// anchored to its original user message across nested questions and trimming.
func recoveryMessages(msgs []provider.Message, turn *Turn) []provider.Message {
	if turn != nil && (turn.separateRecovery || turn.resumePoint != nil) {
		if turn.separateRecovery {
			note := foregroundOnly
			if strings.ContainsAny(turn.Transcript, "，,、") && explanationCue.MatchString(turn.Transcript) {
				note += " 语音识别可能把词拆在逗号两边，还会把字识别成同音字。解释术语时，先把逗号两边连起来读，结合读音和上下文判断这次问的完整词。不要套用上一个问题的词。无法确定就简短确认。保留原始数字、姓名和操作意图。"
			}
			msgs = append(msgs, provider.Message{Role: provider.RoleSystem, Content: note})
		}
		return msgs
	}
	if turn != nil && turn.Transcript != "" && turn.interruption != nil {
		if len(msgs) > 0 && msgs[0].Role == provider.RoleSystem {
			msgs[0].Content += "\n\n" + followupRecoveryInstruction
		} else {
			msgs = append([]provider.Message{{Role: provider.RoleSystem, Content: followupRecoveryInstruction}}, msgs...)
		}
	}

	for i, m := range msgs {
		if m.PlaybackContext != "" {
			msgs[i].Content = recoveryPrefix + m.PlaybackContext + recoverySuffix + m.Content
		}
	}
	return msgs
}
