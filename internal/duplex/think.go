package duplex

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/metrics"
	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/chuanmingliu/golive/internal/requestlog"
	"github.com/chuanmingliu/golive/internal/tools"
)

// This file is the think channel: delegation in both of gpt-live-1's modes,
// the function-call round trip, and the three ways an application talks back.
//
// gpt-live-1 is two models. A conversational one holds the call, and when a
// request needs more than conversation it delegates — to a Responses model
// OpenAI runs (responses mode), or to the application (client mode) — and
// keeps talking while that work happens. golive has one language model and
// arranges it to fit:
//
//	responses        every caller turn goes to the configured backend, with the
//	                 session's delegation.responses settings: its instructions,
//	                 its function tools. Text comes back and is spoken; function
//	                 calls go to the client inside response.event, and their
//	                 results come back through response.item.create and
//	                 response.create.
//	client, always   every caller turn is announced with
//	                 session.delegation.created and golive says nothing itself.
//	                 The application answers with session.commentary.append.
//	client, auto     the backend plays the conversational model. It is given one
//	                 function, delegate, and decides for itself whether a turn
//	                 needs the application.
//
// In all three the conversation is never blocked on backend work. A caller can
// keep talking while a function runs, and its result is read back when the
// floor is next free — "interrupting speech does not cancel backend work".

// pendingResponse is a backend response that ended in function calls and is
// waiting for the application to run them.
type pendingResponse struct {
	delegationID string
	turn         *Turn
	calls        []provider.ToolCall
	outputs      map[string]string
	createdAt    time.Time
	// scripted, when set, is said in place of resuming the model: an async
	// tool's ack. The model hears the result later, as a task_result turn.
	scripted string
	// scriptedTask is the task the ack is for: finished already when the
	// ack is due, it is not said.
	scriptedTask string
	generatedAck bool
	// A task can run without a spoken acknowledgment. Its actual result
	// arrives later and should still follow any unanswered questions.
	asyncSubmitted bool
	// server: the engine's own tools made the calls (onServerCalls), and
	// the continuation is the engine's to retire when the caller has gone
	// on. A client's function result (ContinueResponse) is the point of
	// the delegation and is read back however late it comes.
	server bool
	// Only exact folds into a still-owned task qualify. They need function
	// history, but the task result itself answers the follow-up.
	coalescedCalls map[string]*coalescedTask
}

func (p *pendingResponse) complete() bool {
	for _, c := range p.calls {
		if _, ok := p.outputs[c.ID]; !ok {
			return false
		}
	}
	return true
}

func (p *pendingResponse) missing() []string {
	var ids []string
	for _, c := range p.calls {
		if _, ok := p.outputs[c.ID]; !ok {
			ids = append(ids, c.ID)
		}
	}
	return ids
}

// backendJob is one streaming completion and where its results belong.
type backendJob struct {
	directReply  string
	phoneFilter  phoneReply
	quoteSpeech  *quoteSpeechGuard
	holdProposal bool
	request      string // newest caller input, captured on the loop for skill selection
	turn         *Turn
	delegationID string
	responseID   string
	// front marks the conversational model of client-auto mode. Its stream is
	// the live layer thinking, not a delegation, so none of it is reported in
	// response.event.
	front       bool
	asyncRecall bool
	userPrompt  *tools.UserPromptInput
}

// delegateTool is the one function the conversational model has in client-auto
// mode.
const delegateToolName = "delegate"

var delegateTool = json.RawMessage(`{"type":"function","function":{"name":"delegate",` +
	`"description":"Hand the user's request to the backend application. Use it whenever answering ` +
	`needs information or an action this conversation cannot supply by itself: looking something up, ` +
	`reading or changing a record, booking, cancelling, anything that must be checked rather than ` +
	`recalled. Do not use it for greetings, small talk or clarifying questions.",` +
	`"parameters":{"type":"object","properties":{"request":{"type":"string","description":` +
	`"What the backend should do, in one sentence, including every detail the user gave."}},` +
	`"required":["request"]}}}`)

// delegationPolicy is appended to the instructions of the conversational model
// in client-auto mode. gpt-live-1 asks its users to write this section of the
// prompt themselves; here it is supplied, because without it a general-purpose
// model answers from memory instead of delegating.
const delegationPolicy = "You are the conversational layer of a voice service. A backend application " +
	"can do what you cannot: look things up, read and change records, take actions. When a request " +
	"needs it, call the delegate function, and say in a few words that you are checking. Never state " +
	"a result the backend has not given you, and never guess one while you wait. Results arrive " +
	"later and are spoken for you. Greetings, small talk and clarifying questions you answer yourself."

// queuedCommentary is something an application asked to have said, waiting for
// a moment it can be said in.
type queuedCommentary struct {
	delegationID string
	text         string
}

// Bounds on what a client — or a sideband — can leave queued in a session.
const (
	// maxQueuedItems is how many typed messages, or commentary appends, may
	// be waiting at once.
	maxQueuedItems = 32
	// maxTypedChars bounds typed input waiting for response.create.
	maxTypedChars = 8000
	// maxFunctionOutputChars bounds one function_call_output. It is sent to
	// the backend whole, so it is the backend's context it spends.
	maxFunctionOutputChars = 16000
	// maxInstructionAppends is how many maximum-size instruction appends a
	// session may accumulate.
	maxInstructionAppends = 8
)

func delegationIDOf(turn *Turn) string {
	if turn.DelegationID != "" {
		return turn.DelegationID
	}
	return fmt.Sprintf("%s.%d", turn.ID, turn.Revision)
}

func (e *Engine) clientMode() bool { return e.opts.Delegation == live.DelegationClient }

func (e *Engine) clientAuto() bool {
	return e.clientMode() && e.opts.ClientDelegation == "auto"
}

func (e *Engine) sessionMS() int64 { return time.Since(e.startAt).Milliseconds() }

func (e *Engine) cancelBackend() {
	if e.backendCancel != nil {
		e.backendCancel()
		e.backendCancel = nil
	}
}

// --- starting work ---

// beginGeneration starts whatever answers a turn. spoken says the turn came
// from the caller's voice, which is what gives it a speech-end origin to
// measure latency from.
func (e *Engine) beginGeneration(turn *Turn, reason string, spoken bool) {
	e.bindInterruption(turn)
	if len([]rune(turn.Transcript)) < e.opts.Cfg.Duplex.DelegateMinChars && turn.Transcript != "" {
		return
	}
	if e.hangingUp() {
		// The call is ending; whatever was heard after the goodbye is not
		// answered (it would be cut by the hangup anyway).
		e.log.Debug("hangup: not answering after the farewell", "turn", turn.ID, "reason", reason)
		return
	}
	// Only stamp the origin when it belongs to this turn. While the utterance
	// is still open — which is the case for a mid-pause speculative turn — the
	// engine's speechEndAt is the *previous* utterance's, and stamping it here
	// dated the turn to the last thing the caller said. That is where
	// llm_first_token_ms=16279 came from: a real number, measured from the
	// wrong zero. A speculative turn is stamped when speech actually ends, and
	// a turn nobody spoke has no origin at all.
	if spoken && !e.userOpen && !e.speechEndAt.IsZero() {
		turn.MarkSpeechEnd(e.speechEndAt, e.speechEndMS, e.speechEndSilenceMS)
	}
	// Something the caller said earlier and was never answered — they carried
	// on after a pause that closed the turn, or asked again before the answer
	// came — is still part of what they are asking now.
	if prev := e.lastCommitted; prev != nil && prev.ID != turn.ID {
		e.ensureUserRecorded(prev)
	}

	if turn.Transcript != "" && !turn.Scripted && !turn.busyClose {
		e.planOpener(turn)
		if turn.Opened == "" {
			e.prepareTalkerOpener(turn.Transcript)
			e.attachTalkerOpener(turn)
		}
	}
	e.delegatedAt = time.Now()
	e.delegatedTurn = turn
	e.filled = false
	e.cancelBackend()
	if spoken {
		end := e.speechEndMS
		if e.userOpen {
			end = e.inputMS.Load()
		}
		e.focusNote(turn, e.utterStartMS, end, e.userOpen)
	}

	e.log.Debug("think: delegating",
		"turn", turn.ID,
		"revision", turn.Revision,
		"target", e.opts.Delegation,
		"reason", reason,
		"transcript", turn.Transcript,
		"history_messages", len(e.history))

	if e.clientMode() && !e.clientAuto() {
		// The application owns the work. It will answer with
		// session.commentary.append or session.thinking.append.
		e.announceClientDelegation(turn, delegationIDOf(turn), reason, "")
		e.publishState()
		return
	}
	e.startBackend(turn, reason)
	e.publishState()
}

// announceClientDelegation tells the application there is work for it.
//
// The standard event is held while the turn is still a guess, because a
// delegation is not something gpt-live-1 ever takes back and an application is
// entitled to act on one. In its place, at once, goes a hint that is explicitly
// retractable, for applications that can use the head start.
func (e *Engine) announceClientDelegation(turn *Turn, id, reason, request string) {
	e.registerDelegation(id)
	offset := e.sessionMS()
	e.hintSpeculation(turn, id, live.DelegationClient)
	turn.emitOrHold(live.DelegationCreatedEvent{
		Envelope: live.Envelope{Type: live.ServerDelegationCreated},
		OffsetMS: offset,
		Delegation: live.Delegation{
			ID:           id,
			Type:         "delegation",
			Target:       live.DelegationClient,
			Interruption: turn.interruption,
			Reason:       reason,
			Transcript:   turn.Transcript,
			Request:      request,
		},
	}, e.deps.Emit)
}

// hintSpeculation says, on a golive extension event, that work has started on
// a turn that is still a guess. The standard announcement waits for the guess
// to be confirmed; this does not, and says so.
func (e *Engine) hintSpeculation(turn *Turn, id, target string) {
	if turn.Committed() {
		return
	}
	e.deps.Emit(live.SpeculativeDelegationEvent{
		Envelope:     live.Envelope{Type: live.ExtDelegationSpeculative},
		OffsetMS:     e.sessionMS(),
		DelegationID: id,
		Target:       target,
		Interruption: turn.interruption,
		Transcript:   turn.Transcript,
	})
}

func (e *Engine) directPhoneReply(turn *Turn) string {
	if turn.busyClose {
		return "好的，您先忙。"
	}
	if turn.clarifyAfterClose || needsClarificationAfterClose(e.lastCommitted, turn) {
		return "您刚才想问什么？"
	}
	return e.directQuoteReply(turn)
}

func (e *Engine) startBackend(turn *Turn, reason string) {
	if e.deps.LLM == nil {
		return
	}
	front := e.clientAuto()
	e.respSeq++
	job := backendJob{
		directReply:  e.directPhoneReply(turn),
		phoneFilter:  newPhoneReply(!front && e.quoteConversation() && blockChannelPitch(turn.originalRequest()), turn.originalRequest()),
		turn:         turn,
		request:      e.currentRequest(turn),
		delegationID: delegationIDOf(turn),
		responseID:   fmt.Sprintf("resp_%s_%d", e.opts.SessionID, e.respSeq),
		front:        front,
		asyncRecall:  e.workingMemoryRecall.registration.Enabled,
	}

	// Only actual caller and playback history belong to the filter. The CRM
	// renderer appends business guidance to the latest caller message and
	// would otherwise break the continuity of a corrected question.
	job.phoneFilter.readHistory(e.history)
	if !front {
		job.quoteSpeech = e.newQuoteSpeechGuard(turn)
		// A model can preface a state-changing call with an unverified
		// question. A cut quote needs a single authoritative readback.
		job.holdProposal = e.confirmsQuoteRevisions() && turn.interruption != nil &&
			turn.Transcript != "" && !turn.Scripted && !turn.QuoteResult &&
			(proposedLimit.MatchString(strings.TrimSpace(turn.Transcript)) || liabilityLimit(turn.Transcript) != "")
	}
	if job.directReply == "" && !front && job.phoneFilter.enabled && turn.waitingTask == "" && turn.waitingAnswerFor == nil &&
		turn.resumePoint == nil && turn.combined == nil && !turn.QuoteResult &&
		turn.questionPrefix == "" && !e.productPageOpened && !e.wechatAdded {
		// A complete reporting question is independently answerable when the
		// queue owns the interrupted explanation. Never take over a turn
		// that still has to produce the recovery in the same response.
		standalone := turn.interruption == nil && !e.obligations.pending()
		if standalone {
			job.directReply = e.currentChoiceReply(turn)
		}
		if job.directReply != "" {
			turn.ackOnly = true
		} else if standalone && e.questionLead(turn) {
			turn.ackOnly = true
			job.directReply = "您说。"
		} else if standalone && e.heardQuoteReceipt(turn.Transcript) {
			job.directReply = "好的。"
		} else if standalone && job.phoneFilter.purchase {
			job.directReply = job.phoneFilter.procedureReply(turn.Transcript)
		} else if standalone || turn.separateRecovery {
			job.directReply = job.phoneFilter.reportingSteps(turn.Transcript)
		}
	}
	if !front && reason == "tool_result" && turn.quotePrompt != "" {
		job.directReply = turn.quotePrompt
	}

	if !front && e.userPrompt.Enabled && strings.TrimSpace(turn.Transcript) != "" && turn.waitingTask == "" {
		job.userPrompt = &tools.UserPromptInput{
			CallerText: strings.TrimSpace(turn.Transcript), WechatAdded: e.wechatAdded,
			ProductPageOpened: e.productPageOpened, TrackingStage: e.trackingStage,
		}
		if raw, _ := e.memorySnapshot(); len(raw) > 0 {
			var facts map[string]any
			if json.Unmarshal(raw, &facts) == nil {
				job.userPrompt.Business = facts
			}
		}
		if job.userPrompt.Business == nil {
			job.userPrompt.Business = map[string]any{}
		}
		for k, v := range e.opts.UserPromptBusiness {
			if _, exists := job.userPrompt.Business[k]; !exists {
				job.userPrompt.Business[k] = v
			}
		}
	}
	if !front {
		e.registerDelegation(job.delegationID)
		e.hintSpeculation(turn, job.delegationID, live.DelegationResponses)
		turn.emitOrHold(live.DelegationCreatedEvent{
			Envelope: live.Envelope{Type: live.ServerDelegationCreated},
			OffsetMS: e.sessionMS(),
			Delegation: live.Delegation{
				ID:           job.delegationID,
				Type:         "delegation",
				Target:       live.DelegationResponses,
				Interruption: turn.interruption,
				ResponseID:   job.responseID,
				Reason:       reason,
				Transcript:   turn.Transcript,
			},
		}, e.deps.Emit)
	}

	ctx, cancel := context.WithCancel(e.ctx)
	e.backendCancel = cancel
	e.backendPending.Add(1)
	request := e.backendRequest(e.snapshotMessages(turn, front), front)
	if turn.waitingTask != "" {
		// This completion only acknowledges an already submitted task.
		// New caller requests get their own turn and retain tool access.
		request.Tools = nil
		request.ToolChoice = nil
	}
	e.wechatTurn = nil
	latest := job.request
	if !front && !e.wechatAdded && (strings.Contains(latest, "微信") || strings.Contains(latest, "服务通知")) {
		e.wechatTurn = turn
	}
	if !front && job.asyncRecall && turn.waitingTask == "" {
		e.injectWorkingMemoryRecall(turn, job.request, &request)
	}
	if !front && reason != "tool_result" {
		e.requireQuoteScopeControl(turn, &request)
		e.applyQuoteTurnPolicy(turn, &request)
	}
	go e.runBackend(ctx, cancel, job, request)
}

// backendRequest fills in a completion from the session's settings.
func (e *Engine) backendRequest(msgs []provider.Message, front bool) provider.LLMRequest {
	req := provider.LLMRequest{
		Model:           e.opts.Cfg.BackendModel,
		Messages:        msgs,
		Temperature:     e.opts.Cfg.Temperature,
		MaxTokens:       e.opts.Cfg.MaxOutputTokens,
		DisableThinking: e.opts.Cfg.DisableThinking,
	}
	if front {
		req.Tools = []json.RawMessage{delegateTool}
		req.ToolChoice = "auto"
		return req
	}
	if e.backend.Model != "" {
		req.Model = e.backend.Model
	}
	if e.backend.MaxOutputTokens > 0 {
		req.MaxTokens = e.backend.MaxOutputTokens
	}
	req.Tools = append([]json.RawMessage(nil), e.backend.Tools...)
	req.Tools = append(req.Tools, e.toolDefinitions()...)
	req.ToolChoice = e.backend.ToolChoice
	req.ParallelToolCalls = e.backend.ParallelToolCalls
	return req
}

// systemPrompt assembles the instructions a completion runs under.
//
// The order is fixed and the conversational instructions come first, so the
// text is byte-identical from one turn to the next for as long as nothing is
// appended to it. A provider with a prefix cache then has the longest part of
// the prompt — which is usually this — already processed.
func (e *Engine) systemPrompt(front bool) string {
	e.instrMu.RLock()
	parts := []string{strings.TrimSpace(e.instr)}
	e.instrMu.RUnlock()
	if !e.clientMode() {
		parts = append(parts, strings.TrimSpace(e.backend.Instructions))
	}
	// The engine's own rules for its tools, after the owner's prompt so
	// they stand where a later instruction outweighs an earlier one.
	parts = append(parts, strings.TrimSpace(e.opts.Cfg.InstructionsAppend))
	if !front && e.quoteConversation() {
		parts = append(parts, quoteConversationStyle)
	}
	if front {
		parts = append(parts, delegationPolicy)
	}
	if !front && e.confirmsQuoteRevisions() {
		parts = append(parts, "你正在直接与来电人通话，称呼对方为您。只输出对方应听到的话，不播报内部分析、计划、角色标签。不要用‘客户要的是’‘用户想要’‘我先说明一下’描述对方；例如说‘您想选五百万，目前最高支持四百万。’")
	}
	// The working memory last: everything before it is the same from one
	// turn to the next and stays in the provider's prefix cache.
	if !front {
		parts = append(parts, e.memoryBlock())
	}
	var kept []string
	for _, p := range parts {
		if p != "" {
			kept = append(kept, p)
		}
	}
	return strings.Join(kept, "\n\n")
}

func (e *Engine) currentRequest(turn *Turn) string {
	if turn != nil && turn.Transcript != "" {
		return turn.Transcript
	}
	if e.lastCommitted != nil {
		return e.lastCommitted.Transcript
	}
	return ""
}

// snapshotMessages builds the backend request on the loop goroutine so the
// generation goroutine never touches mutable history.
func (e *Engine) snapshotMessages(turn *Turn, front bool) []provider.Message {
	msgs := make([]provider.Message, 0, len(e.history)+2)
	if system := e.systemPrompt(front); system != "" {
		msgs = append(msgs, provider.Message{Role: provider.RoleSystem, Content: system})
	}
	history := e.history
	if e.skills != nil {
		_, memoryVersion := e.memorySnapshot()
		history = expiredSkillHistory(history, skillScope(turn), memoryVersion)
	}
	msgs = append(msgs, history...)
	if turn != nil && turn.Transcript != "" && !e.recordedUser[turn.ID] {
		msgs = appendCallerTurn(msgs, turn)
	}
	if e.hasInterrupted {
		msgs = scopeInterruptedRequest(msgs, e.currentRequest(turn))
	}
	// Keep this on the current request. Repeated openers in conversation
	// history otherwise teach the model to repeat the same prefix.
	if !front && e.quoteConversation() && turn != nil && turn.Transcript != "" && len(msgs) > 0 && msgs[len(msgs)-1].Role == provider.RoleUser {
		note := quoteReplyNote(msgs)
		if turn.separateRecovery || e.currentQuoteDelivery().automaticContinuation() {
			note = strings.Replace(note, "有未完的解释就接着补完。", "", 1)
		}
		if e.waitingQuoteID(turn) != "" {
			note += "原报价仍在处理。仅简短回应，不重新调用报价，不承诺具体时间。"
		}
		// Keep the caller last. A result, tool continuation or callback must
		// retain its own final message without a reply-style instruction.
		last := len(msgs) - 1
		msgs = append(msgs, msgs[last])
		msgs[last] = provider.Message{Role: provider.RoleSystem, Content: note}
	}
	if turn != nil && turn.OpenerPlanned != "" && !front {
		// After the user's words, so everything before stays in the
		// provider's prefix cache.
		note := openerNote(turn.OpenerPlanned)
		if turn.talkerOpener != nil {
			note = "系统会先播放一句简短的话题开场词或应答词。请直接回答用户，不要重复开场词，也不要依赖开场词才能构成完整句子。"
		}
		msgs = append(msgs, provider.Message{Role: provider.RoleSystem, Content: note})
	}
	if !front && e.tools != nil && e.tools.memory != nil {
		memory, _ := e.memorySnapshot()
		note := businessStateNote(memory)
		if note == "" && e.skills != nil {
			note = wechatBootstrapNote(memory, latestUserText(msgs))
		}
		if note != "" {
			msgs = append(msgs, provider.Message{Role: provider.RoleSystem, Content: note})
		}
	}
	if !front {
		if turn == nil || turn.waitingTask == "" {
			if note := e.quoteRecoveryPrompt(turn); note != "" {
				msgs = append(msgs, provider.Message{Role: provider.RoleSystem, Name: "golive_quote_delivery", Content: note})
			}
		}
		if turn != nil && turn.waitingTask == "" {
			if note := e.quotePricingStateNote(); note != "" {
				msgs = append(msgs, provider.Message{Role: provider.RoleSystem, Content: note})
			}
		}
		if turn != nil && turn.waitingTask != "" {
			msgs = append(msgs, provider.Message{Role: provider.RoleSystem, Content: "当前只生成一句给来电人听的自然确认话。报价任务已经提交并在运行，不能再次调用任何工具，也不要输出代码或工具标签。根据刚确认的保障简短回应一次，不重复上一句，不报尚未返回的价格。"})
		}
	}
	if turn != nil && (turn.Readout != "" || turn.Opening != "") {
		// Scope playback instructions to this request's copy of the task
		// result. The durable result remains authoritative on later turns.
		instruction := "本条回复会先播放开头“" + turn.Opening + "”，请接着说后面的内容。"
		if turn.Readout != "" {
			instruction = "仅本次回复，系统已排队播报报价：“" + turn.Opening + turn.Readout + "”。后续这句话里不得出现任何数字、金额或险种名，不要复述；简短询问客户意见。"
		}
		if n := len(msgs); n > 0 && msgs[n-1].Role == provider.RoleSystem {
			msgs[n-1].Content += "\n" + instruction
		} else {
			msgs = append(msgs, provider.Message{Role: provider.RoleSystem, Content: instruction})
		}
	}
	return recoveryMessages(msgs, turn)
}

// --- running it ---

func (e *Engine) runBackend(ctx context.Context, cancel context.CancelFunc, job backendJob, req provider.LLMRequest) {
	// Released on every way out. The context used to outlive an abandoned
	// stream whenever the turn was superseded by something other than a
	// barge-in, which left the provider's goroutine blocked writing into a
	// channel nobody read, and the HTTP connection under it unavailable for the
	// next request — which then paid a fresh handshake.
	defer cancel()
	turn := job.turn
	ctx = requestlog.WithScope(ctx, requestlog.Scope{SessionID: e.opts.SessionID, TurnID: turn.ID, ResponseID: job.responseID, Purpose: "turn"})

	// The request counts as an answer in progress until it has a speech pipe to
	// show for it, or has failed to get one. See Engine.assistantHasFloor.
	var once sync.Once
	settled := func() {
		once.Do(func() {
			e.backendPending.Add(-1)
			e.wake()
		})
	}
	defer settled()

	// report sends a nested backend event, held back while the turn is a guess.
	report := func(event map[string]any) {
		if job.front {
			return
		}
		turn.emitOrHold(live.ResponseEventEnvelope{
			Envelope:     live.Envelope{Type: live.ServerResponseEvent},
			DelegationID: job.delegationID,
			Event:        rawJSON(event),
		}, e.deps.Emit)
	}

	if job.directReply == "" && !job.front && !job.asyncRecall && turn.waitingTask == "" && turn.waitingAnswerFor == nil && turn.resumePoint == nil {
		req = e.prepareSkills(ctx, job, req)
	}
	if ctx.Err() != nil {
		return
	}
	if job.userPrompt != nil {
		e.renderUserPrompt(req.Messages, *job.userPrompt, turn.ID)
	}
	directReply := job.directReply
	repeatedReadout := turn.readoutFilter()
	if turn.combined != nil {
		req = turn.combined.request(req)
		if !job.front && directReply == "" {
			// A previously approved missing side still goes through every
			// filter below. No need to wait for another rewrite to arrive.
			directReply = turn.combined.fixedComparison()
		}
	} else if turn.resumePoint != nil {
		if !job.front && directReply == "" {
			var followup string
			for i := len(req.Messages) - 1; i >= 0; i-- {
				m := req.Messages[i]
				if m.Role == provider.RoleUser {
					break
				}
				if m.Role == provider.RoleAssistant && m.Content != "" {
					followup = m.Content
					break
				}
			}
			directReply = interruptedDefinition(turn.resumePoint, followup)
		}
		repeatedReadout = newResumeRepeatFilter(req.Messages)
		repeatedReadout.played = completedClauses(turn.resumePoint.Completed)
		req = resumeRequest(req, turn.resumePoint)
	} else if caller := turn.waitingAnswerFor; caller != nil {
		req = waitingAnswerRequest(req, caller)
	}

	var deltas <-chan provider.LLMDelta
	var err error
	if !job.front && directReply != "" {
		reply := make(chan provider.LLMDelta, 1)
		reply <- provider.LLMDelta{Text: directReply}
		close(reply)
		deltas = reply
	} else {
		deltas, err = e.deps.LLM.Stream(ctx, req)
	}
	if err != nil && ctx.Err() == nil && retryable(err) {
		metrics.Default().Retry("llm")
		e.log.Warn("llm stream retrying", "err", err)
		select {
		case <-time.After(200 * time.Millisecond):
		case <-ctx.Done():
			return
		}
		deltas, err = e.deps.LLM.Stream(ctx, req)
	}
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		metrics.Default().ProviderError("llm")
		e.log.Error("llm stream failed", "err", err)
		e.deps.Emit(live.NewError("server_error", "backend_unavailable", err.Error(), ""))
		return
	}
	report(map[string]any{
		"type":     "response.created",
		"response": map[string]any{"id": job.responseID, "object": "response", "status": "in_progress", "model": req.Model},
	})

	pipe := e.newSpeechPipe(turn, false)
	settled()
	var full, combined strings.Builder
	if turn.Opening != "" {
		// A result's fixed opening goes out before the model's first token,
		// from the phrase cache: the caller hears "保费给您计算好了，" at once.
		pipe.PushFixed(turn.Opening, false)
		full.WriteString(turn.Opening)
		turn.AppendResponse(turn.Opening)
	}
	if turn.Readout != "" {
		if len(turn.readoutGroups) == 0 {
			pipe.PushFixed(turn.Readout, true)
		} else {
			for _, group := range turn.readoutGroups {
				pipe.PushFixed(group, true)
			}
		}
		full.WriteString(turn.Readout)
		turn.AppendResponse(turn.Readout)
	}
	// Fixed prefixes are already in Turn.Response; append only the model's
	// continuation when this backend completes.
	fixedBytes := full.Len()

	guard := e.streamingGuard.Stream()
	filter := job.phoneFilter
	limitQuestions := e.opts.Cfg.Duplex.InterruptionRecovery && !job.front && !e.clientMode()
	asked := false
	emitText := func(text string) {
		// Keep listening for usage and tool events, but never append a
		// post-question guess to speech, history or a recovery checkpoint.
		if asked {
			return
		}
		if limitQuestions {
			text, asked = replyThroughQuestion(full.String()[fixedBytes:], text)
		}
		if text == "" {
			return
		}
		full.WriteString(text)
		if e.opts.Cfg.Duplex.InterruptionRecovery {
			// Builder.String shares the accumulated bytes. Later writes only append.
			turn.mu.Lock()
			turn.streamingDraft = full.String()
			turn.mu.Unlock()
		}
		report(map[string]any{
			"type":        "response.output_text.delta",
			"response_id": job.responseID,
			"delta":       text,
		})
		if turn.combined == nil {
			pipe.Push(text)
		}
	}
	var proposal strings.Builder
	emitOrHold := func(text string) {
		if job.holdProposal {
			proposal.WriteString(text)
			return
		}
		emitText(text)
	}
	pushText := func(text string) { emitOrHold(job.quoteSpeech.push(filter.push(text, false), false)) }
	var calls []provider.ToolCall
	var usage provider.TokenUsage
	started := time.Now()
	firstToken := true
	failed := false

	for d := range deltas {
		if ctx.Err() != nil || !e.tracker.IsCurrent(turn) {
			pipe.Abort()
			return
		}
		if d.Err != nil {
			e.log.Error("llm delta error", "err", d.Err)
			e.deps.Emit(live.NewError("server_error", "backend_error", d.Err.Error(), ""))
			failed = true
			break
		}
		if d.Usage != nil {
			usage = *d.Usage
			e.inTok.Add(int64(d.Usage.InputTokens))
			e.outTok.Add(int64(d.Usage.OutputTokens))
			e.cachedTok.Add(int64(d.Usage.CachedInputTokens))
		}
		if d.ToolCall != nil {
			// A provider may still emit a call after tools were removed.
			// This reply belongs to an operation that already started.
			if turn.resumePoint == nil && turn.waitingAnswerFor == nil && turn.waitingTask == "" {
				calls = append(calls, *d.ToolCall)
				continue
			}
			e.log.Warn("ignoring tool call during a spoken continuation", "turn", turn.ID)
		}
		if d.Text == "" {
			continue
		}
		turn.MarkFirstToken()
		if firstToken {
			firstToken = false
			e.log.Debug("think: first token",
				"turn", turn.ID,
				"provider", e.deps.LLM.Name(),
				"model", req.Model,
				"ms", time.Since(started).Milliseconds())
		}
		if turn.combined != nil {
			combined.WriteString(d.Text)
			continue
		}
		pushText(guard.Push(repeatedReadout.Push(d.Text)))
	}

	// A stream that ended because it was cancelled did not complete, and what
	// it had produced so far is not the response.
	if ctx.Err() != nil || !e.tracker.IsCurrent(turn) {
		pipe.Abort()
		return
	}

	if turn.combined != nil {
		text := turn.combinedText(combined.String())
		// A combined answer must have one declarative clause per
		// checkpoint. Retry individually rather than truncate a clause.
		_, asks := replyThroughQuestion("", text)
		if failed || text == "" || (limitQuestions && asks) || !job.quoteSpeech.safeCombined(text) {
			e.log.Warn("turn: invalid combined continuation, retrying separately", "turn", turn.ID)
			e.post(func() { e.settleCombined(turn, "", false) })
		} else {
			pushText(guard.Push(text))
		}
	}
	pushText(guard.Push(repeatedReadout.Flush()))
	if !failed {
		pushText(guard.Flush())
	}
	if !asked && !failed && len(calls) == 0 && e.opts.Cfg.Duplex.QuoteInterruptionRecovery {
		pushText(e.finishQuoteClarification(ctx, turn, full.String()))
	}
	emitOrHold(job.quoteSpeech.push(filter.finish(turn.originalRequest(), !failed && len(calls) == 0 && fixedBytes == 0 && turn.Transcript != ""), true))
	if job.holdProposal {
		s := strings.TrimSpace(proposal.String())
		if limitQuestions {
			s, _ = replyThroughQuestion("", s)
		}
		// Don't swallow an actual explanation or an unrelated tool answer.
		if failed || len(calls) != 1 || calls[0].Name != "quote_total" || !singleProposalQuestion(s) {
			emitText(proposal.String())
		}
	}
	text := full.String()
	if turn.combined != nil {
		pipe.pushCombined(text[fixedBytes:])
	}
	turn.AppendResponse(text[fixedBytes:])
	if !failed && len(calls) == 0 && turn.combined == nil && (!turn.Scripted || turn.resumePoint != nil) && !turn.QuoteResult {
		turn.mu.Lock()
		turn.finalAnswer = !filter.clarified
		turn.mu.Unlock()
	}
	e.log.Debug("think: backend complete",
		"reply_filtered", filter.stopped, "clarification", filter.clarified,
		"turn", turn.ID,
		"chars", len([]rune(text)),
		"tool_calls", len(calls),
		"cached_prompt_tokens", usage.CachedInputTokens,
		"ms", time.Since(started).Milliseconds())
	// Closing a silent pipe wakes the scheduler. Posting a call and
	// executing it are separate events. Keep the caller current across
	// that gap, including speculative calls still waiting for commitment.
	if len(calls) > 0 && !failed && !job.front {
		turn.dispatchPending.Store(true)
	}
	pipe.Close()

	if len(calls) > 0 && !failed {
		// A function call is the one thing here that cannot be unsaid: the
		// application will run it. So it waits until the turn it came from is
		// certain, and if that turn is abandoned instead, nobody ever hears of
		// it.
		if !turn.awaitCommit(ctx.Done()) {
			if turn.dispatchPending.Swap(false) {
				e.wake()
			}
			return
		}
		// Registered before it is announced: an application on the same machine
		// can answer a call faster than a goroutine can be scheduled, and a
		// result for a call the engine has not yet recorded would be refused.
		if job.front {
			e.post(func() { e.onDelegateCalls(job, calls) })
		} else if mine, theirs := e.splitCalls(calls); len(theirs) == 0 {
			e.postToolDispatch(turn, func() { e.onServerCalls(job, mine) })
		} else {
			if len(mine) > 0 {
				// Both kinds in one response: the engine's are run and their
				// outputs wait with the application's; the backend resumes
				// when all are in.
				e.postToolDispatch(turn, func() { e.onServerCallsAmong(job, mine, theirs) })
			} else {
				// Capture the settled application batch; calls is reassigned
				// below while this callback may already be running.
				e.postToolDispatch(turn, func() { e.onToolCalls(job, theirs) })
			}
			calls = theirs
			for i, call := range calls {
				report(map[string]any{
					"type":         "response.output_item.done",
					"response_id":  job.responseID,
					"output_index": i,
					"item": map[string]any{
						"type":      "function_call",
						"id":        "fc_" + call.ID,
						"call_id":   call.ID,
						"name":      call.Name,
						"arguments": call.Arguments,
						"status":    "completed",
					},
				})
			}
		}
	}
	if text != "" {
		report(map[string]any{
			"type":         "response.output_item.done",
			"response_id":  job.responseID,
			"output_index": len(calls),
			"item": map[string]any{
				"type":    "message",
				"role":    "assistant",
				"status":  "completed",
				"content": []map[string]any{{"type": "output_text", "text": text}},
			},
		})
	}
	status := "completed"
	if failed {
		status = "failed"
	}
	report(map[string]any{
		"type": "response." + status,
		"response": map[string]any{
			"id":     job.responseID,
			"object": "response",
			"status": status,
			"model":  req.Model,
			"usage": map[string]any{
				"input_tokens":         usage.InputTokens,
				"output_tokens":        usage.OutputTokens,
				"total_tokens":         usage.InputTokens + usage.OutputTokens,
				"input_tokens_details": map[string]any{"cached_tokens": usage.CachedInputTokens},
			},
		},
	})
}

// --- function calls: responses mode ---

// onToolCalls records that a backend response is waiting on the application.
//
// Nothing goes into conversation history here. The calls and their results are
// added together, when the results are in — a chat backend requires each tool
// message to follow the assistant message that asked for it, and a call left in
// history with no result (the application never answered, the caller hung up)
// poisons every later request.
func (e *Engine) onToolCalls(job backendJob, calls []provider.ToolCall) {
	// The question has to be on record before the calls it led to.
	if job.turn.interruption != nil && !job.turn.separateRecovery && e.tracker.IsCurrent(job.turn) && !e.hasWaitingAnswer() {
		e.waitingAnswer = &toolWaitingAnswer{caller: job.turn}
	}
	e.ensureUserRecorded(job.turn)

	if old, ok := e.pending[job.delegationID]; ok {
		for _, c := range old.calls {
			delete(e.callIndex, c.ID)
		}
	} else {
		e.pendingOrder = append(e.pendingOrder, job.delegationID)
	}
	e.pending[job.delegationID] = &pendingResponse{
		delegationID: job.delegationID,
		turn:         job.turn,
		calls:        calls,
		outputs:      map[string]string{},
		createdAt:    time.Now(),
	}
	for _, c := range calls {
		e.callIndex[c.ID] = job.delegationID
	}
	e.log.Debug("think: waiting on the application for function results",
		"delegation", job.delegationID, "calls", len(calls))
	// Bound what an application that never answers can leave behind.
	for len(e.pendingOrder) > 16 {
		e.dropPending(e.pendingOrder[0])
	}
}

func (e *Engine) dropPending(id string) {
	if p, ok := e.pending[id]; ok {
		for _, c := range p.calls {
			delete(e.callIndex, c.ID)
		}
		delete(e.pending, id)
	}
	for i, v := range e.pendingOrder {
		if v == id {
			e.pendingOrder = append(e.pendingOrder[:i], e.pendingOrder[i+1:]...)
			break
		}
	}
}

// SubmitItem accepts response.item.create: a function result, or a message the
// user typed. Neither starts anything; response.create does.
func (e *Engine) SubmitItem(item live.ResponseItem, clientEventID string) {
	e.post(func() {
		switch item.Type {
		case "function_call_output":
			id, ok := e.callIndex[item.CallID]
			if !ok {
				e.deps.Emit(live.NewError("invalid_request_error", "unknown_call_id",
					fmt.Sprintf("no pending tool call with call_id %q", item.CallID), clientEventID))
				return
			}
			if n := len([]rune(string(item.Output))); n > maxFunctionOutputChars {
				e.deps.Emit(live.NewError("invalid_request_error", "content_too_long",
					fmt.Sprintf("the function output is %d characters; the limit is %d. Return what the "+
						"model needs to answer, not the whole record.", n, maxFunctionOutputChars), clientEventID))
				return
			}
			e.pending[id].outputs[item.CallID] = string(item.Output)
		case "message":
			if item.Role != "" && item.Role != provider.RoleUser {
				e.deps.Emit(live.NewError("invalid_request_error", "unsupported_item",
					fmt.Sprintf("only user messages can be queued; got role %q", item.Role), clientEventID))
				return
			}
			text := strings.TrimSpace(item.Content.Text())
			if text == "" {
				e.deps.Emit(live.NewError("invalid_request_error", "empty_content",
					"the message has no input_text content", clientEventID))
				return
			}
			queued := len([]rune(text))
			for _, t := range e.typed {
				queued += len([]rune(t))
			}
			if len(e.typed) >= maxQueuedItems || queued > maxTypedChars {
				e.deps.Emit(live.NewError("invalid_request_error", "content_too_long",
					fmt.Sprintf("too much typed input is waiting for response.create (the limit is %d "+
						"messages and %d characters)", maxQueuedItems, maxTypedChars), clientEventID))
				return
			}
			e.typed = append(e.typed, text)
		default:
			e.deps.Emit(live.NewError("invalid_request_error", "unsupported_item",
				fmt.Sprintf("item type %q is not supported; use function_call_output or message", item.Type),
				clientEventID))
		}
	})
}

// ContinueResponse is response.create: resume every backend response whose
// function results are all in, and start on any typed input that is queued.
func (e *Engine) ContinueResponse(clientEventID string) {
	e.post(func() {
		var ready, missing []string
		for _, id := range e.pendingOrder {
			if p := e.pending[id]; p.complete() {
				ready = append(ready, id)
			} else {
				missing = append(missing, p.missing()...)
			}
		}
		for _, id := range ready {
			p := e.pending[id]
			e.dropPending(id)
			e.continuations = append(e.continuations, p)
		}
		if len(ready) == 0 && len(e.typed) == 0 && len(missing) > 0 {
			e.deps.Emit(live.NewError("invalid_request_error", "tool_outputs_missing",
				"response.create needs a function_call_output for every pending call first; still waiting on "+
					strings.Join(missing, ", "), clientEventID))
			return
		}
		if len(e.typed) > 0 {
			e.startTypedTurn()
		}
		e.drainDeferred()
	})
}

// startTypedTurn answers text the user typed. It takes the floor the way a
// spoken question would.
func (e *Engine) startTypedTurn() {
	if e.openingProtected() || e.openingInput != nil {
		e.openingTyped = true
		return
	}
	text := strings.Join(e.typed, "\n")
	e.typed = nil
	if e.assistantHasFloor() {
		e.yieldFloor(false)
	}
	turn := e.tracker.Begin(text, false)
	e.specTurn = nil
	turn.typedInput = true
	e.commitTurn(turn)
	e.beginGeneration(turn, "typed_input", false)
}

// startContinuation resumes a backend response with its function results.
func (e *Engine) startContinuation(p *pendingResponse) {
	e.recordContinuation(p)
	if e.deliveredQuoteCovers(p) {
		e.log.Info("quote: delivered result covers calling continuation", "turn", p.turn.ID, "task", e.tools.lastResult.ID)
		return
	}
	if e.quoteConfirmationAnswered(p) {
		e.log.Info("quote: confirmation question answered in calling turn", "turn", p.turn.ID)
		return
	}
	if e.quoteControlAnswered(p) {
		e.log.Info("quote: control answered in calling turn", "turn", p.turn.ID)
		return
	}

	if p.scripted != "" || p.generatedAck {
		// Both configured and generated acknowledgments wait for the same
		// ready-result grace. Fast results go directly to their readout.
		ts := e.tools
		if ts == nil {
			return
		}
		if ts.tasks[p.scriptedTask] == nil {
			e.sayAck(p) // already ready: release the result without a timer
			return
		}
		if ts.ackGraceStarted == nil {
			ts.ackGraceStarted = map[string]bool{}
		}
		ts.ackGraceStarted[p.scriptedTask] = true
		grace := e.quoteAckGrace(p)
		time.AfterFunc(grace, func() { e.post(func() { e.sayAck(p) }) })
		return
	}
	if task := e.coveringCoalescedTask(p); task != nil {
		e.log.Info("tools: a coalesced follow-up is answered by its task result", "turn", p.turn.ID, "task", task.ID, "calls", len(p.calls))
		return
	}
	e.resumeToolSpeech(p)
}

func (e *Engine) resumeToolSpeech(p *pendingResponse) {
	prompt := e.quotePromptReply(p)
	if p.generatedAck {
		prompt = e.runningQuoteReply(p)
	}
	turn := e.tracker.Begin("", false)
	turn.quotePrompt = prompt
	turn.skillScope = skillScope(p.turn)
	turn.DelegationID = p.delegationID
	turn.originRequest = p.turn.originalRequest()
	turn.continuationOrigin = taskOriginFromTurn(p.turn)
	e.bindStageReadback(p, turn)
	if p.generatedAck {
		// A generated wait reply can include an independent explanation.
		turn.ackOnly = !explanationCue.MatchString(turn.originRequest) && !checkoutQuestion(NormalizePhrase(turn.originRequest))
		turn.waitingTask = p.scriptedTask
	}
	e.specTurn = nil
	e.commitTurn(turn)
	attrs := []any{"delegation", p.delegationID, "turn", turn.ID, "calls", len(p.calls), "waited_ms", time.Since(p.createdAt).Milliseconds()}
	if origin := turn.continuationOrigin; !origin.speechEndAt.IsZero() {
		attrs = origin.appendTiming(attrs, turn)
		e.log.Info("tools: continuing with function results", attrs...)
	}
	e.log.Debug("think: resuming the backend with function results", attrs...)
	e.beginGeneration(turn, "tool_result", false)
}

// ackGrace is how long a submitted task is given to finish before its ack
// is said: a result inside it is delivered instead, with no wait announced.
var ackGrace = 400 * time.Millisecond

// sayAck says an async tool's ack if its task is still running and the
// floor is free. Loop goroutine.
func (e *Engine) sayAck(p *pendingResponse) {
	ts := e.tools
	if ts == nil || !ts.ackPending[p.scriptedTask] {
		return
	}
	delete(ts.ackPending, p.scriptedTask)
	delete(ts.ackGraceStarted, p.scriptedTask)
	if e.obligations.pending() && (!e.currentQuoteReceipt(p) || e.runningQuoteReply(p) == "") {
		return
	}
	if p.generatedAck && e.continuationSuperseded(p) {
		e.maybeDeliver()
		return
	}
	if ts.tasks[p.scriptedTask] == nil {
		// Done within the grace: no "请您稍等" for a wait that did not happen.
		// The owner's rule of 23:15 on 10-23 had a quick real result still
		// announced with the ack, for the 15 ms placeholder rules; with the
		// pre-quotations (10-26) a cached hit is the common case, and the
		// caller heard 保费呢，→ 正在给您计算保费 → 保费给您计算好了 before the
		// figure (the 09:39 call of 10-28). The posthook still says the
		// premium was worked out; the ack only delayed it by 3–4 s. Revised
		// by the owner, 11:31 on 10-28.
		e.log.Info("tools: the task finished within the ack's grace; not saying the ack", "task", p.scriptedTask)
		e.maybeDeliver()
		return
	}
	if e.hangingUp() || e.deferredSpeechBlocked() {
		return
	}
	if e.userOpen || e.awaitingFinal() || e.assistantHasFloor() || e.waitingForCallerCue() || e.hasWaitingAnswer() {
		// Somebody is speaking — the model's own sentence, as often as not
		// ("好的，我帮您算一下" on the 22:39 call of 10-24, and the ack was
		// dropped). The ack waits for the floor, as long as the task runs.
		if ts.tasks[p.scriptedTask] != nil {
			ts.ackPending[p.scriptedTask] = true
			ts.ackGraceStarted[p.scriptedTask] = true
			time.AfterFunc(150*time.Millisecond, func() { e.post(func() { e.sayAck(p) }) })
			return
		}
		e.log.Info("tools: the task finished while its ack waited for the floor; not saying it", "task", p.scriptedTask)
		return
	}
	if e.submissionAlreadyAnnounced(p) {
		e.log.Info("tools: submission already announced by calling turn", "turn", p.turn.ID, "task", p.scriptedTask)
		return
	}
	if p.generatedAck {
		e.resumeToolSpeech(p)
		return
	}
	origin := ts.origins[p.scriptedTask]
	followsOrigin := p.turn == e.tracker.Current() && e.completedOriginOpener(origin)
	ackText := quoteAcknowledgment(p.scripted, followsOrigin)
	turn := e.tracker.Begin("", false)
	turn.DelegationID = p.delegationID
	turn.originRequest = p.turn.originalRequest()
	turn.ackOnly = true
	turn.Scripted = true
	if followsOrigin {
		origin.ackTurnID = turn.ID
		ts.origins[p.scriptedTask] = origin
	}
	e.specTurn = nil
	e.commitTurn(turn)
	e.log.Info("tools: saying the ack in place of the model", "turn", turn.ID, "task", p.scriptedTask, "chars", len([]rune(ackText)))
	pipe := e.newSpeechPipe(turn, true)
	pipe.Push(ackText)
	pipe.Close()
	turn.AppendResponse(ackText)
}

// --- function calls: the conversational model delegating ---

func (e *Engine) onDelegateCalls(job backendJob, calls []provider.ToolCall) {
	e.ensureUserRecorded(job.turn)
	n := 0
	for _, call := range calls {
		if call.Name != delegateToolName {
			e.log.Warn("think: the conversational model called a function it was not given",
				"name", call.Name)
			continue
		}
		var args struct {
			Request string `json:"request"`
		}
		_ = json.Unmarshal([]byte(call.Arguments), &args)

		id := job.delegationID
		if n > 0 {
			id = fmt.Sprintf("%s.%d", job.delegationID, n)
		}
		n++
		e.announceClientDelegation(job.turn, id, "model", strings.TrimSpace(args.Request))
		// Closed in history at once, so the conversation stays well formed
		// whether or not the application ever answers.
		e.history = append(e.history,
			provider.Message{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{call}},
			provider.Message{
				Role:       provider.RoleTool,
				Name:       call.Name,
				ToolCallID: call.ID,
				Content: "Delegated to the application as " + id +
					". Its result has not arrived yet and will be spoken when it does; do not guess it.",
			})
	}
	if n > 0 {
		e.trimHistory()
		// The wait the holding filler covers starts now, not when the caller
		// stopped talking.
		e.delegatedAt = time.Now()
		e.delegatedTurn = job.turn
		e.filled = false
	}
}

// --- delegation ids ---

func (e *Engine) registerDelegation(id string) {
	if e.delegations[id] {
		return
	}
	e.delegations[id] = true
	e.delegationOrder = append(e.delegationOrder, id)
	for len(e.delegationOrder) > 256 {
		delete(e.delegations, e.delegationOrder[0])
		e.delegationOrder = e.delegationOrder[1:]
	}
}

func (e *Engine) forgetDelegation(id string) {
	// Anything an application already sent for it is withdrawn with it. An
	// application that acts on the early hint can answer a guess before the
	// guess is abandoned, and that answer is to a question nobody asked.
	if id != "" && len(e.commentary) > 0 {
		kept := e.commentary[:0]
		for _, c := range e.commentary {
			if c.delegationID != id {
				kept = append(kept, c)
			}
		}
		e.commentary = kept
	}
	if !e.delegations[id] {
		return
	}
	delete(e.delegations, id)
	for i, v := range e.delegationOrder {
		if v == id {
			e.delegationOrder = append(e.delegationOrder[:i], e.delegationOrder[i+1:]...)
			break
		}
	}
}

// checkDelegation rejects an append that names a delegation this session never
// announced. Null — session-wide — is always fine.
func (e *Engine) checkDelegation(id, clientEventID string) bool {
	if id == "" || e.delegations[id] {
		return true
	}
	e.deps.Emit(live.NewError("invalid_request_error", "unknown_delegation_id",
		fmt.Sprintf("delegation_id %q is not a delegation this session announced; use null for session-wide context",
			id), clientEventID))
	return false
}

func (e *Engine) ack(kind, delegationID, clientEventID string) {
	at := e.sessionMS()
	e.deps.Emit(live.AckEvent{
		Envelope:      live.Envelope{Type: kind},
		ClientEventID: clientEventID,
		DelegationID:  delegationID,
		StartMS:       &at,
		EndMS:         &at,
	})
}

// --- the application talking back ---

// AppendInstructions adds trusted system-level guidance mid-session.
func (e *Engine) AppendInstructions(delegationID, content, clientEventID string) {
	if strings.TrimSpace(content) == "" {
		return
	}
	e.post(func() {
		if !e.checkDelegation(delegationID, clientEventID) {
			return
		}
		// Each append is bounded by the session; this bounds the sum, which is
		// what the backend is sent on every turn from now on.
		limit := e.opts.Cfg.Duplex.MaxAppendChars * maxInstructionAppends
		n := len([]rune(content))
		if limit > 0 && e.appendedChars+n > limit {
			e.deps.Emit(live.NewError("invalid_request_error", "content_too_long",
				fmt.Sprintf("session.instructions.append has added %d characters to this session and "+
					"the limit is %d; they are sent with every request to the backend",
					e.appendedChars, limit), clientEventID))
			return
		}
		e.appendedChars += n
		e.instrMu.Lock()
		if e.instr == "" {
			e.instr = content
		} else {
			e.instr += "\n" + content
		}
		e.instrMu.Unlock()
		e.noteContext()
		e.ack(live.ServerInstructionsAppended, delegationID, clientEventID)
	})
}

// AppendThinking records backend context that must inform the conversation but
// must not be spoken. This is the quiet half of client delegation: progress an
// application knows about, injected without taking the floor.
func (e *Engine) AppendThinking(delegationID, content, clientEventID string) {
	if strings.TrimSpace(content) == "" {
		return
	}
	e.post(func() {
		if !e.checkDelegation(delegationID, clientEventID) {
			return
		}
		e.history = append(e.history, provider.Message{
			Role:    provider.RoleSystem,
			Content: "[backend] " + content,
		})
		e.trimHistory()
		e.ack(live.ServerThinkingAppended, delegationID, clientEventID)
	})
}

// AppendCommentary hands the engine text to speak. In client-delegation mode
// this is how an application's answer reaches the user.
//
// It is acknowledged at once and spoken when it can be: not over the caller,
// and not through the middle of something the assistant is already saying.
// Two updates sent close together are said one after the other, in order — the
// second used to cut the first off mid-word.
func (e *Engine) AppendCommentary(delegationID, content, clientEventID string) {
	if strings.TrimSpace(content) == "" {
		return
	}
	e.post(func() {
		if !e.checkDelegation(delegationID, clientEventID) {
			return
		}
		if len(e.commentary) >= maxQueuedItems {
			e.deps.Emit(live.NewError("invalid_request_error", "commentary_queue_full",
				fmt.Sprintf("%d commentary appends are already waiting to be spoken; send the next "+
					"when session.output_transcript.delta shows them going out", maxQueuedItems), clientEventID))
			return
		}
		e.commentary = append(e.commentary, queuedCommentary{delegationID: delegationID, text: content})
		e.ack(live.ServerCommentaryAppended, delegationID, clientEventID)
		e.drainDeferred()
	})
}

// wake asks the loop to look again at whatever is waiting for the floor. It
// never blocks: the tick is the fallback.
func (e *Engine) wake() {
	e.post(func() {
		// Match the periodic check's ordering. If the deferred ack is what
		// releases a result, sayAck performs that delivery itself.
		e.maybeDeliver()
		e.drainDeferred()
	})
}

// A synchronous tool result finishes the caller's current request. It must
// keep the floor ahead of a recovery turn, which would otherwise replace
// the origin and can take several seconds to speak. Never promote an async
// task's acknowledgment, an older server response or a client delegation.
func (e *Engine) currentFunctionResult() bool {
	if len(e.continuations) == 0 {
		return false
	}
	p := e.continuations[0]
	return p.server && !p.asyncSubmitted && p.scriptedTask == "" && p.scripted == "" && !p.generatedAck &&
		len(p.coalescedCalls) == 0 && len(p.calls) > 0 && p.complete() && p.turn != nil &&
		p.turn.Transcript != "" && p.turn.Committed() && !p.turn.Scripted && e.tracker.IsCurrent(p.turn)
}

// drainDeferred starts the next thing that has been waiting for a quiet caller
// and a free floor: a function result to read back, then something an
// application asked to have said.
func (e *Engine) drainDeferred() {
	// A confirmation may already have played in the calling turn. Record
	// its synchronous receipt without speaking or releasing the wait.
	if e.awaitingReply && e.currentFunctionResult() && e.quoteConfirmationAnswered(e.continuations[0]) {
		p := e.continuations[0]
		e.continuations[0] = nil
		e.continuations = e.continuations[1:]
		e.recordContinuation(p)
	}
	if e.simFloor.held || e.simFloor.last != nil || e.simFloor.active() {
		return
	}
	// A caller who answered during the protected greeting already has
	// the floor. Commit that input before deciding whether to wait.
	if e.drainOpeningInput() || e.deferredSpeechBlocked() {
		return
	}
	if e.hasWaitingAnswer() {
		if !e.waitingForCallerCue() && !e.userOpen && !e.awaitingFinal() && e.hold == nil && !e.assistantHasFloor() && e.liveSpeculation() == nil && !e.muted && !e.hangingUp() {
			e.speakWaitingAnswer()
		}
		return
	}
	if e.waitingForCallerCue() {
		return
	}
	// Do not replace the submitting turn in the short ready-result grace.
	// Task completion, supersession and sayAck all release this hold.
	if ts := e.tools; e.obligations.pending() && ts != nil && ts.ackGraceStarted[ts.quoteTaskID] {
		if origin := e.tracker.Current(); origin != nil && ts.origins[ts.quoteTaskID].turnID == origin.ID {
			return
		}
	}
	receipt := e.obligations.pending() && len(e.continuations) > 0 &&
		e.currentQuoteReceipt(e.continuations[0]) && e.runningQuoteReply(e.continuations[0]) != ""
	if e.obligations.pending() && (e.currentFunctionResult() || receipt) {
		if e.muted || e.hangingUp() || e.ctx == nil || e.ctx.Err() != nil {
			return
		}
	} else if e.drainObligations() {
		return
	}
	if len(e.continuations) == 0 && len(e.commentary) == 0 {
		e.maybeResumeQuoteTotal()
		return
	}
	if e.userOpen || e.awaitingFinal() || e.assistantHasFloor() || e.waitingForCallerCue() {
		return
	}
	if len(e.continuations) > 0 {
		p := e.continuations[0]
		if p.scripted == "" {
			// A quick tool's continuation arrives off the loop, whenever
			// the tool returns; by then the caller may have gone on. The
			// result delivery has had these guards since ISS-094; the
			// continuation had none, and a late one took the floor over a
			// newer question — and threw away the head start begun on it
			// (startContinuation clears specTurn), a whole backend round
			// on top of the stale answer.
			if p.server && e.continuationSuperseded(p) {
				if p.generatedAck {
					delete(e.tools.ackPending, p.scriptedTask)
					delete(e.tools.ackGraceStarted, p.scriptedTask)
				}
				e.continuations[0] = nil
				e.continuations = e.continuations[1:]
				e.recordContinuation(p)
				e.log.Info("tools: a late continuation is not resumed; the caller has gone on",
					"turn", p.turn.ID, "calls", len(p.calls), "waited_ms", time.Since(p.createdAt).Milliseconds())
				e.drainDeferred()
				return
			}
			if e.hold != nil || e.liveSpeculation() != nil {
				return
			}
		}
		e.continuations[0] = nil
		e.continuations = e.continuations[1:]
		e.startContinuation(p)
		return
	}
	text := e.commentary[0].text
	e.commentary = e.commentary[1:]

	turn := e.tracker.Current()
	if turn == nil || !e.tracker.IsCurrent(turn) || !turn.Committed() {
		// Unsolicited commentary (a push notification, say) still deserves
		// a turn of its own so truncation accounting works.
		turn = e.tracker.Begin("", false)
		e.specTurn = nil
		e.commitTurn(turn)
	}
	pipe := e.newSpeechPipe(turn, false)
	pipe.Push(text)
	pipe.Close()
	turn.AppendResponse(text)
}

// continuationSuperseded says the caller has moved on from the turn whose
// function results this continuation carries: that turn was killed, or a
// newer turn of the caller's own words has been committed since. The
// results still go into the history, where the newer answer can use them;
// the model is not resumed to answer a question the caller has left.
// Judged only for the engine's own tools' continuations (pendingResponse.
// server): an application's late function result is still read back
// (TestConversationContinuesWhileAFunctionIsPending).
func (e *Engine) continuationSuperseded(p *pendingResponse) bool {
	if p.turn == nil {
		return false
	}
	cur := e.tracker.Current()
	if cur != nil && cur.waitingAnswerFor == p.turn {
		return false
	}
	if p.turn.Dead() {
		return true
	}
	return cur != nil && cur != p.turn && cur.Transcript != "" && !cur.Scripted && cur.Committed()
}

// SetBackend replaces the session's delegation.responses settings for
// subsequent generations.
func (e *Engine) SetBackend(b BackendOptions) {
	b.Tools = append([]json.RawMessage(nil), b.Tools...)
	e.post(func() { e.backend = b })
}

// --- warming the provider's prefix cache ---

// maybeWarmPrefix sends the conversation so far to the backend with a
// one-token limit as the caller starts to speak, when the profile asks for it.
//
// A backend's time to first token grows with the prompt, and on a long persona
// prompt it is the largest number in the whole cascade. Providers that cache a
// prompt prefix skip the part they have seen — but only once it is in the
// cache, and the request that puts it there is the one the caller is waiting
// on. This puts it there a sentence earlier, with a request nobody waits on.
//
// It costs the prompt's tokens on every utterance and returns nothing a
// provider without such a cache can use, which is why it is off unless asked
// for. See duplex.backend_prefix_warm.
func (e *Engine) maybeWarmPrefix() {
	if !e.opts.Cfg.Duplex.BackendPrefixWarm {
		return
	}
	e.warmPrefix("utterance opened")
}

// warmAtOpening is the same request at the two moments of a call when nobody
// can be waiting on the backend: when the session opens, and when the opening
// line starts to play. See duplex.backend_prefix_warm_start.
func (e *Engine) warmAtOpening(reason string) {
	if !e.opts.Cfg.Duplex.BackendPrefixWarmStart {
		return
	}
	e.warmPrefix(reason)
}

func (e *Engine) warmPrefix(reason string) {
	if e.deps.LLM == nil {
		return
	}
	if e.clientMode() && !e.clientAuto() {
		return // no model call is coming
	}
	if time.Since(e.lastWarm) < 3*time.Second {
		return
	}
	e.lastWarm = time.Now()
	front := e.clientAuto()
	req := e.backendRequest(e.snapshotMessages(nil, front), front)
	req.MaxTokens = 1
	go func() {
		// Every copy, to its end: with a pool of keys behind the backend each
		// copy goes to a different account, and each account keeps its own
		// cache. Racing them would warm one.
		ctx, cancel := context.WithTimeout(provider.WithEveryCopy(requestlog.WithScope(e.ctx, requestlog.Scope{SessionID: e.opts.SessionID, Purpose: "prefix_warm"})), 5*time.Second)
		defer cancel()
		started := time.Now()
		deltas, err := e.deps.LLM.Stream(ctx, req)
		if err != nil {
			e.log.Debug("think: prefix warm failed", "err", err)
			return
		}
		for d := range deltas {
			if d.Usage != nil {
				e.inTok.Add(int64(d.Usage.InputTokens))
				e.outTok.Add(int64(d.Usage.OutputTokens))
				e.cachedTok.Add(int64(d.Usage.CachedInputTokens))
			}
		}
		e.log.Debug("think: prefix warmed", "reason", reason, "ms", time.Since(started).Milliseconds())
	}()
}

// postToolDispatch hands off the turn in one engine-loop operation. The
// submission itself may synchronously queue a receipt or start a continuation,
// so the hold ends on entry, not when an asynchronous tool finishes.
func (e *Engine) postToolDispatch(turn *Turn, submit func()) {
	e.post(func() {
		turn.dispatchPending.Store(false)
		submit()
	})
}
