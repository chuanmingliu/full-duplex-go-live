package duplex

import (
	"regexp"

	"encoding/json"
	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/chuanmingliu/golive/internal/tools"
)

type toolWaitingAnswer struct {
	caller *Turn
	text   string
}

func (e *Engine) collectWaitingAnswer(turn *Turn, calls []provider.ToolCall) []provider.ToolCall {
	calls = append([]provider.ToolCall(nil), calls...)
	for i := range calls {
		if e.tools.byName[calls[i].Name].Builtin != "" {
			continue
		}
		args, answer := tools.TakeWaitingAnswer(calls[i].Arguments)
		calls[i].Arguments = args
		if turn.separateRecovery && answer == "" {
			continue
		}
		if (answer != "" || turn.interruption != nil) && turn.Transcript != "" && e.tracker.IsCurrent(turn) && !e.hasWaitingAnswer() {
			if turn.interruption != nil && !turn.separateRecovery {
				answer = ""
			} // Generate from the captured playback boundary.
			// A new interruption can take this draft before playback.
			if e.opts.Cfg.Duplex.InterruptionRecovery && !e.clientMode() {
				answer, _ = replyThroughQuestion("", answer)
			}
			e.waitingAnswer = &toolWaitingAnswer{caller: turn, text: answer}
		}
	}
	return calls
}
func (e *Engine) hasWaitingAnswer() bool {
	if a := e.waitingAnswer; a != nil && !e.tracker.IsCurrent(a.caller) {
		// Keep this answer private until the interrupting words are final.
		if current := e.tracker.Current(); e.managesObligations() && (e.userOpen || e.awaitingFinal() || e.hold != nil || (current != nil && current.Transcript != "" && !current.Committed())) {
			return true
		}
		e.waitingAnswer = nil
	}
	return e.waitingAnswer != nil
}
func (e *Engine) speakWaitingAnswer() {
	a := e.waitingAnswer
	e.waitingAnswer = nil
	t := e.tracker.Begin("", false)
	t.Scripted = true
	t.waitingAnswerFor = a.caller
	t.originRequest = a.caller.originalRequest()
	t.DelegationID = a.caller.DelegationID
	e.specTurn = nil
	e.commitTurn(t)
	if a.text == "" {
		e.startBackend(t, "interrupted_tool_wait")
		return
	}
	pipe := e.newSpeechPipe(t, false)
	pipe.Push(a.text)
	pipe.Close()
	t.AppendResponse(a.text)
}

// The tool is already dispatched. Build the foreground reply from the same
// playback data as an ordinary interruption, without dispatching it again.
func waitingAnswerRequest(req provider.LLMRequest, caller *Turn) provider.LLMRequest {
	req.Tools = nil
	req.ToolChoice = nil
	req.Messages = append(req.Messages, provider.Message{Role: provider.RoleSystem,
		Content: "A tool is handling the requested operation. Answer any independent follow-up now. Use the supplied playback checkpoint when present. Answer the new question first, then resume the unfinished idea. Skip completed segments. Treat the segment at interruption as only partly heard. Use the remaining draft or reconstruct the next point from the original request. Do not announce a wait, repeat the tool call, or invent its result. If the caller redirects or stops, honor that."})
	msg := provider.Message{Role: provider.RoleUser, Content: caller.Transcript}
	if caller.separateRecovery {
		req.Messages[len(req.Messages)-1].Content = foregroundOnly + " The operation is already in progress."
	} else if caller.interruption != nil {
		checkpoint, _ := json.Marshal(caller.interruption)
		msg.Content = recoveryPrefix + string(checkpoint) + recoverySuffix + caller.Transcript
	}
	req.Messages = append(req.Messages, msg)
	return req
}

var holdingReply = regexp.MustCompile(`^(?:好的?|嗯+|行|明白了?|请?[您你]?稍等(?:一下|一会儿?)?|` +
	`我(?:先|来)?(?:帮[您你]|给[您你])?(?:查查?|查询|看看?|算算?|确认)(?:一?下|一会儿?)?|` +
	`(?:这会儿|我)?正在(?:帮您|给您)?(?:查询|计算|核实|确认)[\p{Han}]{0,6}|` +
	`ok(?:ay)?|sure|onemoment(?:please)?|pleasewait|letmecheck|justasecond)+$`)
