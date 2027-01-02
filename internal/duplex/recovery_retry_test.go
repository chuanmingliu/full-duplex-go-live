package duplex

import (
	"strings"
	"testing"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/chuanmingliu/golive/internal/provider/mock"
)

func TestResumeKeepsUnplayedTailAcrossPartialRetries(t *testing.T) {
	for _, tc := range []struct{ request, done, segment, tail, fragment string }{
		{"Why does a thermos work?", "A vacuum slows heat transfer.", "The lid also matters.", "It stops vapor escaping.", "The"},
		{"怎么从车站走到公园？", "先过桥。", "再左转。", "沿河走到第二个路口。", "再"},
	} {
		t.Run(tc.request, func(t *testing.T) {
			o := speechObligation{checkpoint: live.InterruptionContext{ItemID: "initial", Request: tc.request, Completed: tc.done, Segment: tc.segment, Draft: tc.tail}}
			for _, cut := range []live.InterruptionContext{
				{ItemID: "retry1", Request: tc.request, Draft: tc.fragment},
				{ItemID: "retry2", Request: tc.request, Segment: tc.segment},
			} {
				o.advance(cut)
				req := resumeRequest(provider.LLMRequest{}, &o.checkpoint)
				body := req.Messages[len(req.Messages)-1].Content
				if o.checkpoint.Completed != tc.done || !strings.Contains(body, tc.tail) || !strings.Contains(body, tc.segment) {
					t.Fatalf("lost unfinished point on %s: %s", cut.ItemID, body)
				}
			}
		})
	}
}

func TestResumeTailFollowsPlaybackAndCorrections(t *testing.T) {
	for _, tc := range []struct{ name, done, segment, draft, wantDone, wantSegment, wantDraft string }{
		{"some progress", "Turn left.", "Cross", "", "Go north.Turn left.", "Cross", "the bridge."},
		{"unplayed suffix", "Turn left.", "", "", "Go north.Turn left.", "", "Cross the bridge."},
		{"complete", "Turn left.Cross the bridge.", "", "", "Go north.Turn left.Cross the bridge.", "", ""},
		{"changed direction", "", "Turn right.", "Take the ferry.", "Go north.", "Turn right.", "Take the ferry."},
		{"new progress", "Use the shortcut.", "Walk", "", "Go north.Use the shortcut.", "Walk", ""},
		{"changed amount", "", "", "Turn left. Cross two bridges.", "Go north.", "", "Turn left. Cross two bridges."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := speechObligation{checkpoint: live.InterruptionContext{ItemID: "old", Request: "Which way?", Completed: "Go north.", Segment: "Turn left.", Draft: "Cross the bridge."}}
			cp := live.InterruptionContext{ItemID: "new", Revision: 2, Request: "Which way?", Completed: tc.done, Segment: tc.segment, Draft: tc.draft}
			o.advance(cp)
			got := o.checkpoint
			if got.ItemID != cp.ItemID || got.Revision != 2 || got.Completed != tc.wantDone || got.Segment != tc.wantSegment || got.Draft != tc.wantDraft {
				t.Errorf("unexpected playback record: %+v", got)
			}
		})
	}
}

func TestResumeRetryRetainsPointThroughCallerCommits(t *testing.T) {
	e, _, _, _ := newAckHandoffTest(t)
	e.opts.Delegation = live.DelegationResponses
	e.opts.Cfg.Duplex.InterruptionRecovery = true
	e.deps.LLM = mock.NewLLM()
	e.userOpen = true
	cp := live.InterruptionContext{ItemID: "source", Request: "Why does a thermos stay warm?", Completed: "A vacuum limits conduction.", Segment: "The lid seals the opening.", Draft: "It keeps water vapor inside."}
	e.enqueueSpeech(cp)
	for _, step := range []struct{ fragment, followup string }{
		{"The", "What is a vacuum?"},
		{"The lid", "What is conduction?"},
		{"The lid seals", "What about air?"},
	} {
		q := &e.obligations
		resumed := e.tracker.Begin("", false)
		resumed.Scripted = true
		q.bindResume(resumed, q.next())
		e.commitTurn(resumed)
		resumed.AppendResponse(step.fragment)
		e.captureInterruption()
		e.commitTurn(e.beginCallerTurn(step.followup, false))
		if len(q.stack) != 1 || q.next() == nil {
			t.Fatalf("lost or duplicated answer after %q", step.fragment)
		}
		got := q.next().checkpoint
		if got.ItemID != resumed.ID || got.Completed != cp.Completed || got.Segment != cp.Segment || got.Draft != cp.Draft {
			t.Fatalf("wrong checkpoint after %q: %+v", step.fragment, got)
		}
	}
	e.commitTurn(e.beginCallerTurn("Forget that.", false))
	if e.obligations.pending() {
		t.Fatal("explicit cancellation kept the old answer")
	}
}
