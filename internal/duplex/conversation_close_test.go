package duplex

import (
	"context"
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/chuanmingliu/golive/internal/provider/mock"
	"github.com/chuanmingliu/golive/internal/tools"
)

const busyClosing = "好的，那您先忙，我先不打扰了。"

// A busy caller interrupted an explanation. After acknowledging the end
// of the conversation the engine immediately started the explanation again.
func TestAcceptedCloseRetiresInterruptedSpeech(t *testing.T) {
	opts := quoteConfig()
	opts.Cfg.Duplex.InterruptionRecovery = true
	opts.Cfg.Duplex.PhraseCache = false
	opts.Cfg.Duplex.PlaybackPaced = true
	opts.Cfg.Duplex.PlaybackLeadMS = 40
	opts.ClientRate = opts.Cfg.ClientRate
	c := newCollector(opts.ClientRate)
	model := &recordingLLM{inner: obligationModel{}}
	e := New(opts, Deps{LLM: model, TTS: &mock.TTS{MSPerRune: 16, ChunkMS: 20}, Emit: c.emit})
	defer e.Close()
	e.ctx = context.Background()
	e.toolExec = &slowQuote{}
	e.setupTools()
	e.wg.Add(1)
	go func() { defer e.wg.Done(); e.player.Run(&e.gen) }()
	ask := func(text string) *Turn {
		turn := e.beginCallerTurn(text, false)
		e.commitTurn(turn)
		return turn
	}
	question := ask("医保外用药怎么选？")
	question.AppendResponse("医保外用药可以单独给三者、司机和乘客加。")
	e.captureInterruption()
	closeTurn := ask("我这会儿忙，先说到这儿吧。")
	if !e.obligations.pending() {
		t.Fatal("the caller's words alone must not discard pending speech")
	}
	closeTurn.AppendResponse(busyClosing)
	pipe := e.newSpeechPipe(closeTurn, false)
	pipe.PushFixed(busyClosing, false)
	pipe.Close()
	waitFor(t, "closing acknowledgement", 2*time.Second, func() bool {
		e.runPosted()
		e.maybeDeliver()
		e.drainDeferred()
		return closeTurn.Timings().CompletedNaturally
	})
	if e.obligations.pending() || e.tracker.Current() != closeTurn || len(model.requests()) != 0 || c.allOutput() != busyClosing {
		t.Fatalf("stale response after farewell, pending=%v current=%v speech=%q", e.obligations.pending(), e.tracker.Current().ID, c.allOutput())
	}
	if e.hangingUp() {
		t.Fatal("discarding speech should not force a hangup")
	}
	later := ask("等等，保费是多少？")
	_, id, _ := e.submitTask(backendJob{turn: later}, provider.ToolCall{ID: "new", Name: "quote_total", Arguments: "{}"}, e.tools.byName["quote_total"])
	if id == "" || later.interruption != nil {
		t.Fatal("new caller request did not start cleanly")
	}
	e.enqueueSpeech(live.InterruptionContext{ItemID: later.ID, Request: "为什么会这样？"})
	if !e.obligations.pending() {
		t.Fatal("new speech cannot be queued")
	}
}

func closeReceipt(turn *Turn, said string, cut bool) *playbackCompletion {
	return &playbackCompletion{report: PlaybackReport{owner: turn, TurnID: turn.ID, Revision: turn.Revision, Generation: turn.Generation, SpokenText: said, TotalMS: 720}, truncated: cut}
}

func TestCloseRequiresCallerAndPlayedFarewell(t *testing.T) {
	for _, tc := range []struct {
		name, words, reply string
		cut, stale, drop   bool
	}{
		{"busy", "这会儿忙，这会儿忙成这样吧。", busyClosing, false, false, true},
		{"busy without farewell", "我这会儿忙，先说到这儿吧。", "您先忙，改天再联系。", false, false, true},
		{"goodbye", "好，就这样，拜拜。", "好的，再见。", false, false, true},
		{"english", "I have to go.", "Okay, goodbye.", false, false, true},
		{"no delay farewell", "我这会儿忙。", "好的，那就先不耽误您了。", false, false, true},
		{"interrupted farewell", "我这会儿忙。", "好的，那就先不耽误您了。", true, false, false},
		{"no answer", "我这会儿忙。", "明白了。", false, false, false},
		{"negated", "我现在不忙，继续吧。", busyClosing, false, false, false},
		{"pause", "我这会儿忙，稍等一下。", busyClosing, false, false, false},
		{"short request", "我这会儿忙，先说价格。", busyClosing, false, false, false},
		{"question", "我现在忙，总共多少钱？", busyClosing, false, false, false},
		{"mid sentence", "我忙。", "那您先忙，稍后我再给您报价格。", false, false, false},
		{"truncated", "这会儿忙。", busyClosing, true, false, false},
		{"stale", "这会儿忙。", busyClosing, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _, _, _ := newAckHandoffTest(t)
			e.opts.Delegation = live.DelegationResponses
			e.deps.LLM = mock.NewLLM()
			e.opts.Cfg.Duplex.InterruptionRecovery = true
			e.obligations.stack = []*speechObligation{{checkpoint: live.InterruptionContext{Request: "请介绍一下保险。"}}}
			turn := e.beginCallerTurn(tc.words, false)
			e.commitTurn(turn)
			if tc.stale {
				e.commitTurn(e.beginCallerTurn("等等，先把报价给我。", false))
			}
			e.postPlaybackCompletion(closeReceipt(turn, tc.reply, tc.cut).report, tc.cut)
			if e.deferredSpeechBlocked() != tc.drop {
				t.Fatalf("unexpected close barrier for %s", tc.name)
			}
			e.runPosted()
			if e.obligations.pending() == tc.drop {
				t.Fatalf("pending=%v, want dropped=%v", e.obligations.pending(), tc.drop)
			}
		})
	}
}

func TestAcceptedCloseDropsPendingQuoteAndCallbacks(t *testing.T) {
	e, _, task, p := newAckHandoffTest(t)
	e.opts.Delegation = live.DelegationResponses
	e.opts.Cfg.Duplex.QuoteInterruptionRecovery = true
	e.opts.Cfg.Duplex.InterruptionRecovery = true
	e.deps.LLM = mock.NewLLM()
	e.tools.recent = map[string]recentCall{"quote_total": {id: "ready", at: time.Now()}}
	p.server = true
	e.continuations = []*pendingResponse{p}
	ready := &tools.Task{ID: "ready", Tool: tools.Tool{Name: "quote_total"}}
	e.tools.deliveries = []taskDelivery{{task: ready}}
	turn := e.beginCallerTurn("我现在忙，先这样。", false)
	e.commitTurn(turn)
	e.waitingAnswer = &toolWaitingAnswer{caller: turn}
	e.quoteFollowup = &live.InterruptionContext{Request: "解释一下保障。"}
	old := &tools.Task{ID: "old", Tool: tools.Tool{Name: "quote_total"}}
	d := &quoteDelivery{task: old, status: "interrupted", total: quoteTotalPlayback{amount: "1234", owner: "old", pending: true}}
	e.tools.quoteDelivery = d
	e.postPlaybackCompletion(closeReceipt(turn, busyClosing, false).report, false)
	e.maybeDeliver()
	e.drainDeferred()
	if e.tracker.Current() != turn {
		t.Fatal("deferred speech overtook the closing receipt")
	}
	e.runPosted()
	e.noteQuotePlayback(&Turn{ID: "old", quoteDelivery: d}, PlaybackReport{}, true)
	e.onTaskDone(task)
	e.sayAck(p)
	e.maybeDeliver()
	e.drainDeferred()
	if e.tools.quoteDelivery.automaticContinuation() || e.waitingAnswer != nil || e.quoteFollowup != nil || len(e.continuations) > 0 || len(e.tools.deliveries) > 0 || len(e.tools.tasks) > 0 || len(e.tools.recent) > 0 || e.tracker.Current() != turn {
		t.Fatal("old callbacks still eligible after the close")
	}
}
