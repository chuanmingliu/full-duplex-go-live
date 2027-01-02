package duplex

import (
	"context"
	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider"
	"testing"
)

// Reproduce the exact order of the G55 replay: a wake from the closing
// speech pipe runs before a newly posted tool submission on the engine loop.
func TestToolHandoffBlocksOlderSpeechOnlyThroughDispatch(t *testing.T) {
	e, p := newLateContinuationTest(t)
	e.opts.Cfg.Duplex.InterruptionRecovery = true
	e.enqueueSpeech(live.InterruptionContext{ItemID: "older", Request: "怎么选保额？", Segment: "可以先看责任限额。"})
	if !e.obligations.pending() {
		t.Fatal("fixture lost interrupted answer")
	}
	turn := p.turn
	turn.dispatchPending.Store(true)
	// A wake may have entered drainDeferred before the backend published
	// the call, then observed the pipe close in the middle of its tick.
	if !e.assistantHasFloor() {
		t.Fatal("floor free between pipe close and registration")
	}
	e.drainDeferred()
	if e.tracker.Current() != turn || !e.obligations.pending() || e.obligations.next().owner != nil {
		t.Fatal("prior answer reclaimed the floor before submission")
	}
	seen := false
	e.postToolDispatch(turn, func() {
		seen = true
		if turn.dispatchPending.Load() || e.tracker.Current() != turn {
			t.Fatal("tool lost submitting turn")
		}
		e.drainDeferred()
	})
	e.drainDeferred()
	if e.tracker.Current() != turn || !turn.dispatchPending.Load() {
		t.Fatal("posting released the hold ahead of the loop")
	}
	e.runPosted()
	if !seen || turn.dispatchPending.Load() || e.tracker.Current() == turn {
		t.Fatal("interrupted answer stayed blocked after dispatch")
	}
}

func TestLateToolDispatchDoesNotBlockNewTurn(t *testing.T) {
	e, p := newLateContinuationTest(t)
	p.turn.dispatchPending.Store(true)
	newer := e.tracker.Begin("换个问题。", false)
	e.commitTurn(newer)
	e.continuations = append(e.continuations, p)
	e.drainDeferred()
	if e.tracker.Current() != newer || len(e.continuations) != 0 {
		t.Fatal("stale dispatch held the next caller")
	}
}

// Hold the engine loop while the model emits a silent tool call. Verify
// that the actual backend keeps the handoff protected until registration,
// without waiting for an application to return its result.
func TestBackendToolCallProtectsHandoff(t *testing.T) {
	e, p := newLateContinuationTest(t)
	e.deps.LLM = &waitPlaybackFixture{}
	e.opts.Cfg.Duplex.InterruptionRecovery = true
	e.enqueueSpeech(live.InterruptionContext{ItemID: "initial", Request: "保额是什么意思？", Segment: "保额是最高赔付金额。"})
	ctx, cancel := context.WithCancel(e.ctx)
	defer cancel()
	e.backendPending.Add(1)
	e.runBackend(ctx, cancel, backendJob{turn: p.turn, delegationID: "claim", responseID: "receipt"}, provider.LLMRequest{})
	if !p.turn.dispatchPending.Load() {
		t.Fatal("backend released before registering its call")
	}
	e.drainDeferred()
	if e.tracker.Current() != p.turn {
		t.Fatal("retry displaced an unregistered call")
	}
	e.runPosted()
	if p.turn.dispatchPending.Load() || len(e.pendingOrder) != 1 {
		t.Fatalf("expected one registered call, got %d", len(e.pendingOrder))
	}
}
