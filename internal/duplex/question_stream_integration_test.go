package duplex

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/chuanmingliu/golive/internal/provider/mock"
	"github.com/chuanmingliu/golive/internal/tools"
)

// Leave the stream open after the unwanted text. This exposes what a second
// interruption could capture before the backend reports completion.
type questionStreamModel struct {
	drained chan struct{}
	finish  chan struct{}
	tool    bool
}

func (*questionStreamModel) Name() string { return "question-stream" }
func (m *questionStreamModel) Stream(ctx context.Context, req provider.LLMRequest) (<-chan provider.LLMDelta, error) {
	select {
	case <-m.drained:
		return (&oneDeltaLLM{text: "明白，先讲报案流程。"}).Stream(ctx, req)
	default:
	}
	out := make(chan provider.LLMDelta)
	go func() {
		defer close(out)
		for _, s := range []string{"您刚才想问", "的是续保保费的事吧", "？出险次数多，", "来年保费会受影响。", ""} {
			select {
			case out <- provider.LLMDelta{Text: s}:
			case <-ctx.Done():
				return
			}
		}
		close(m.drained)
		select {
		case <-m.finish:
		case <-ctx.Done():
			return
		}
		if m.tool {
			select {
			case out <- provider.LLMDelta{ToolCall: &provider.ToolCall{Name: "quote_total", ID: "after_question", Arguments: "{}"}}:
			case <-ctx.Done():
			}
		}
	}()
	return out, nil
}

func TestStreamedQuestionYieldsBeforeUnsolicitedAnswer(t *testing.T) {
	const question = "您刚才想问的是续保保费的事吧？"
	for _, tool := range []bool{false, true} {
		name := "conversation"
		if tool {
			name = "tool_after_text"
		}
		t.Run(name, func(t *testing.T) {
			opts := quoteConfig()
			opts.Cfg.Duplex.InterruptionRecovery = true
			opts.Cfg.Duplex.Opener = false
			opts.Cfg.Duplex.PhraseCache = false
			opts.Cfg.Duplex.BackendPrefixWarm = false
			opts.Cfg.Duplex.BackendPrefixWarmStart = false
			if !tool {
				opts.Cfg.Tools = nil
			}
			model := &questionStreamModel{drained: make(chan struct{}), finish: make(chan struct{}), tool: tool}
			llm := &recordingLLM{inner: model}
			tts := mock.NewTTS()
			tts.MSPerRune = 24
			q := observedQuote{req: make(chan tools.Request, 2), delay: 300 * time.Millisecond}
			c := newCollector(opts.Cfg.ClientRate)
			e := startQuoteEngine(t, opts, Deps{ASR: mock.NewASR(""), LLM: llm, TTS: tts, Emit: c.emit}, q)
			submit := func(s string) {
				e.SubmitItem(live.ResponseItem{Type: "message", Role: "user", Content: live.TextContent("input_text", s)}, "")
				e.ContinueResponse("")
			}
			submit("帮我核算一下，再问我想了解哪一项。")
			select {
			case <-model.drained:
			case <-time.After(3 * time.Second):
				t.Fatal("the engine did not drain the stream")
			}
			first := e.tracker.Current()
			first.mu.Lock()
			draft := first.streamingDraft
			first.mu.Unlock()
			close(model.finish)
			if strings.Contains(draft, "出险次数") || strings.Contains(draft, "来年保费") {
				t.Fatalf("unspoken answer leaked into interruption draft %q", draft)
			}
			if tool {
				select {
				case req := <-q.req:
					if req.CallID != "after_question" {
						t.Fatalf("unexpected call %q", req.CallID)
					}
				case <-time.After(2 * time.Second):
					t.Fatal("question discarded the tool call")
				}
				waitFor(t, "quote ready", 2*time.Second, func() bool {
					for _, ev := range c.taskEvents() {
						if ev.Status == "done" {
							return true
						}
					}
					return false
				})
			}
			waitFor(t, "question playback", 3*time.Second, func() bool { return first.Timings().CompletedNaturally })
			first.mu.Lock()
			response := first.Response
			first.mu.Unlock()
			if got := c.allOutput(); got != question || response != question || c.audioMS() == 0 {
				t.Fatalf("output=%q response=%q", got, response)
			}
			floor := make(chan bool, 1)
			e.post(func() {
				e.drainDeferred()
				e.maybeDeliver()
				floor <- e.awaitingReply && !e.obligations.pending() && e.tracker.Current() == first
			})
			select {
			case held := <-floor:
				if !held {
					t.Fatal("question did not hold the floor or queued an invented obligation")
				}
			case <-time.After(2 * time.Second):
				t.Fatal("engine loop did not report the question state")
			}
			if tool {
				for _, ev := range c.taskEvents() {
					if ev.Status == "delivered" {
						t.Fatal("quote took the caller's floor")
					}
				}
			}
			submit("不是，我想了解报案流程。")
			waitFor(t, "answer to correction", 3*time.Second, func() bool { return strings.Contains(c.allOutput(), "报案流程") })
			requests := llm.requests()
			if len(requests) < 2 {
				t.Fatalf("missing follow-up, %d model requests", len(requests))
			}
			var heard, correction bool
			for _, msg := range requests[1].Messages {
				if strings.Contains(msg.Content, "出险次数多") || strings.Contains(msg.Content, "来年保费会受影响") {
					t.Fatal("discarded explanation was passed to the next turn")
				}
				heard = heard || msg.Role == provider.RoleAssistant && msg.Content == question
				correction = correction || msg.Role == provider.RoleUser && strings.Contains(msg.Content, "报案流程")
			}
			if !heard || !correction {
				t.Fatalf("next request lost the question or caller reply, question=%v caller=%v", heard, correction)
			}
			if tool {
				waitFor(t, "result released after caller reply", 3*time.Second, func() bool {
					for _, ev := range c.taskEvents() {
						if ev.Status == "delivered" {
							return true
						}
					}
					return false
				})
			}
		})
	}
}
