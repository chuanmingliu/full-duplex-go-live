package duplex

import (
	"encoding/json"
	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/chuanmingliu/golive/internal/provider/mock"
	"strings"
	"testing"
	"time"
)

func TestWaitingAnswerBeforeReadyCallback(t *testing.T) {
	for _, status := range []string{"quote", "ready"} {
		t.Run(status, func(t *testing.T) {
			e, _, task, p := newAckHandoffTest(t)
			tts := mock.NewTTS()
			tts.MSPerRune = 3
			voice := &textsTTS{inner: tts}
			e.deps.TTS = voice
			task.Result.Output = []byte(`{"status":"` + status + `"}`)
			task.Submitted = time.Now().Add(-time.Minute)
			e.continuations = append(e.continuations, p)
			answer := "A vacuum contains very little matter. The lid reduces heat loss at the opening."
			calls := e.collectWaitingAnswer(p.turn, []provider.ToolCall{{Name: "lookup", Arguments: `{"id":7,"_golive_waiting_answer":"` + answer + `"}`}})
			if calls[0].Arguments != `{"id":7}` {
				t.Fatal(calls)
			}
			e.onTaskDone(task)
			if e.tools.delivered != 0 {
				t.Fatal("ready result overtook queued answer")
			}
			e.drainDeferred()
			cur := e.tracker.Current()
			if cur.waitingAnswerFor != p.turn || cur.Response != answer {
				t.Fatal("unfinished answer was not selected for speech")
			}
			// Hold the floor deterministically, regardless of synthesis speed.
			e.backendPending.Store(1)
			e.maybeDeliver()
			if e.tools.delivered != 0 {
				t.Fatal("callback interrupted speech")
			}
			finishWaitingPlayback(t, e)
			e.backendPending.Store(0)
			if got := strings.ReplaceAll(strings.Join(voice.asked(), ""), " ", ""); got != strings.ReplaceAll(answer, " ", "") {
				t.Fatalf("synthesized %q", got)
			}
			e.drainDeferred()
			e.maybeDeliver()
			e.maybeDeliver()
			if e.tools.delivered != 1 {
				t.Fatalf("expected one callback, got %d", e.tools.delivered)
			}
		})
	}
}
func TestWaitingAnswerDropsSupersededQuestion(t *testing.T) {
	e, _, _, p := newAckHandoffTest(t)
	e.collectWaitingAnswer(p.turn, []provider.ToolCall{{Name: "lookup", Arguments: `{"_golive_waiting_answer":"The lid slows heat loss."}`}})
	e.tracker.Begin("Forget the thermos.", false)
	if e.hasWaitingAnswer() {
		t.Fatal("stale answer survived topic change")
	}
}

func TestWaitingAnswerPreservesSynchronousCallback(t *testing.T) {
	e, _, _, p := newAckHandoffTest(t)
	e.ensureUserRecorded(p.turn)
	tts := mock.NewTTS()
	tts.MSPerRune = 3
	e.deps.TTS = tts
	p.server = true
	p.scripted = ""
	p.outputs["call1"] = `{"status":"ready"}`
	e.collectWaitingAnswer(p.turn, []provider.ToolCall{{Name: "lookup", Arguments: `{"_golive_waiting_answer":"A vacuum contains very little matter."}`}})
	e.drainDeferred()
	waiting := e.tracker.Current()
	e.backendPending.Store(1)
	e.continueWith(p)
	if len(e.continuations) != 1 || e.tracker.Current() != waiting {
		t.Fatal("synchronous result lost or interrupted the answer")
	}
	finishWaitingPlayback(t, e)
	e.backendPending.Store(0)
	e.drainDeferred()
	if e.tracker.Current() == waiting || len(e.continuations) != 0 || len(e.history) < 2 {
		t.Fatalf("synchronous callback latest=%s waiting=%s queued=%d history=%+v", e.tracker.Current().ID, waiting.ID, len(e.continuations), e.history)
	}
}

func finishWaitingPlayback(t *testing.T, e *Engine) {
	t.Helper()
	e.wg.Add(1)
	go func() { defer e.wg.Done(); e.player.Run(&e.gen) }()
	select {
	case <-e.speech.Load().done:
	case <-time.After(5 * time.Second):
		t.Fatal("synthesis did not finish")
	}
	until := time.Now().Add(8 * time.Second)
	for e.player.Active() {
		if time.Now().After(until) {
			t.Fatal("playback did not finish")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestWaitingAnswerUsesPlaybackCheckpointForAnyTool(t *testing.T) {
	e, _, _, p := newAckHandoffTest(t)
	p.turn.Transcript = "While you look that up, what does aperture mean?"
	p.turn.interruption = &live.InterruptionContext{Request: "Explain exposure and focus.", Completed: "Exposure determines brightness.", Segment: "To focus", Draft: "Adjust the focal distance."}
	calls := e.collectWaitingAnswer(p.turn, []provider.ToolCall{{Name: "lookup", Arguments: "{}"}})
	if !e.hasWaitingAnswer() || e.waitingAnswer.text != "" || calls[0].Arguments != "{}" {
		t.Fatal("expected generation from the interrupted turn")
	}
	req := waitingAnswerRequest(provider.LLMRequest{Tools: []json.RawMessage{json.RawMessage("{}")}, ToolChoice: "required"}, e.waitingAnswer.caller)
	last := req.Messages[len(req.Messages)-1].Content
	for _, want := range []string{p.turn.Transcript, p.turn.interruption.Request, p.turn.interruption.Completed, p.turn.interruption.Segment, p.turn.interruption.Draft} {
		if !strings.Contains(last, want) {
			t.Errorf("missing playback context %q", want)
		}
	}
	if len(req.Tools) > 0 || req.ToolChoice != nil {
		t.Fatal("foreground generation can dispatch another tool")
	}
}
