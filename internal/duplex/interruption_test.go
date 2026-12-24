package duplex

import (
	"strings"
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider"
)

func TestInterruptionRecoveryAtPlaybackBoundary(t *testing.T) {
	for _, mode := range []string{"off", "cut", "finish_sentence", "queue", "internal delivery"} {
		t.Run(mode, func(t *testing.T) {
			e, _, _, p := newAckHandoffTest(t)
			e.opts.Cfg.Duplex.InterruptionRecovery = mode != "off"
			e.opts.OnNewQuery = mode
			original := p.turn
			e.player.mu.Lock()
			e.player.owner = original
			e.player.activeTurn = original.ID
			e.player.activeGen, e.player.activeRevision = original.Generation, original.Revision
			e.player.turnStarted = time.Now().Add(-500 * time.Millisecond)
			e.player.cfg.Paced = true
			e.player.emittedMS = 1000
			e.player.spoken = []spokenSpan{{text: "First.", endMS: 100}, {text: "Second.", endMS: 700}}
			e.player.mu.Unlock()
			original.AppendResponse("**First.**\n\nSecond. Third.")
			e.yieldFor(true, mode != "internal delivery")
			want := mode == "cut" || mode == "finish_sentence"
			if !want {
				if e.pendingInterruption != nil {
					t.Fatalf("unexpected checkpoint %+v", e.pendingInterruption)
				}
				return
			}
			checkpoint := e.pendingInterruption
			if checkpoint == nil || checkpoint.Completed != "First." || checkpoint.Segment != "Second." ||
				checkpoint.Draft != "Third." || checkpoint.ItemID != original.ID {
				t.Fatalf("wrong playback boundary: %+v", checkpoint)
			}
			guess := e.tracker.Begin("Example?", true)
			e.bindInterruption(guess)
			if guess.interruption != checkpoint || e.pendingInterruption == nil {
				t.Fatal("a provisional transcript consumed the checkpoint")
			}
			e.runPosted() // the asynchronous receipt cannot overwrite the checkpoint
			next := e.tracker.Revise(guess.ID, "Actually, explain it differently.", true)
			e.commitTurn(next)
			e.ensureUserRecorded(next)
			msgs := e.snapshotMessages(next, false)
			last := msgs[len(msgs)-1]
			if !strings.Contains(last.Content, "Third.") || !strings.HasSuffix(last.Content, next.Transcript) ||
				e.pendingInterruption != nil {
				t.Fatalf("revised request missing its private context: %+v", last)
			}
			if raw := e.history[len(e.history)-1].Content; !strings.HasSuffix(raw, next.Transcript) || strings.Contains(raw, "Third.") {
				t.Fatal("unspoken draft leaked into conversation text")
			}
			// Later user turns see this event in chronological history only.
			later := e.tracker.Begin("Change the subject.", false)
			e.commitTurn(later)
			if later.interruption != nil {
				t.Fatal("old checkpoint attached to unrelated turn")
			}
		})
	}
}

func TestRecoveryForInterruptedScriptedTurn(t *testing.T) {
	e, c, _, _ := newAckHandoffTest(t)
	e.opts.Cfg.Duplex.InterruptionRecovery = true
	turn := e.tracker.Begin("", false)
	e.commitTurn(turn)
	turn.Scripted = true
	turn.AppendResponse("Your appointment is at noon.")
	e.captureInterruption()
	next := e.tracker.Begin("What time?", false)
	e.commitTurn(next)
	e.announceClientDelegation(next, "answer", "final_transcript", "")
	event := c.find(func(v any) bool { _, ok := v.(live.DelegationCreatedEvent); return ok })
	if event == nil {
		t.Fatal("manual delegation missing")
	}
	got := event.(live.DelegationCreatedEvent).Delegation.Interruption
	if got == nil || got.ItemID != turn.ID || got.Draft != turn.Response {
		t.Fatalf("manual client cannot recover the scripted reply: %+v", got)
	}
}

func TestRecoveryWhileSpeakerAttributionIsPending(t *testing.T) {
	e, _, _, prior := newAckHandoffTest(t)
	e.opts.Cfg.Duplex.InterruptionRecovery = true
	e.hold = &floorHold{}
	e.backendPending.Add(1)
	prior.turn.AppendResponse("The first explanation.")
	guess := e.beginCallerTurn("Can you give an example?", true)
	if guess.interruption == nil || guess.interruption.ItemID != prior.turn.ID || e.pendingInterruption != nil {
		t.Fatalf("lost provisional outgoing owner: %+v", guess.interruption)
	}
	e.commitTurn(guess)
	if e.hold.interruption != nil {
		t.Fatal("delayed hold resolution could reattach the old checkpoint")
	}
	e.vetoTurn(guess)
	if e.pendingInterruption != guess.interruption {
		t.Fatal("discarding another speaker's question lost the original answer")
	}
}

func TestRecoveryDraftAlignment(t *testing.T) {
	for _, tc := range []struct{ raw, done, cut, want string }{
		{"**Delay**.\n\nThroughput is a rate. For example, …", "Delay.", "Throughput is a rate.", "For example, …"},
		{"One. Two. Three.", "One.Two.", "", "Three."},
		{"A different draft.", "", "Numbers from a different revision.", ""},
		{"报价，合计三千元。", "报价，", "合计三千元。", ""},
	} {
		if got := remainingDraft(tc.raw, tc.done, tc.cut); got != tc.want {
			t.Errorf("remainingDraft(%q, %q, %q) = %q, want %q", tc.raw, tc.done, tc.cut, got, tc.want)
		}
	}
}

func TestNestedInterruptionKeepsBothRequestsInOrder(t *testing.T) {
	e, _, _, _ := newAckHandoffTest(t)
	e.opts.Cfg.Duplex.InterruptionRecovery = true
	e.tools = nil
	explain := e.tracker.Begin("Explain latency and throughput.", false)
	e.commitTurn(explain)
	explain.AppendResponse("Latency is elapsed time. Throughput is work per second.")
	e.captureInterruption()
	clarify := e.beginCallerTurn("What does elapsed mean?", false)
	e.commitTurn(clarify)
	e.recordTurn(clarify, clarify.ID, "The clock starts")
	clarify.AppendResponse("The clock starts when a request begins and stops when it ends.")
	e.captureInterruption()
	again := e.beginCallerTurn("Give me an example, then continue.", false)
	e.commitTurn(again)
	var notes []string
	for _, m := range e.snapshotMessages(again, false) {
		if m.PlaybackContext != "" {
			notes = append(notes, m.Content)
		}
	}
	if len(notes) != 2 || !strings.Contains(notes[0], "Throughput is work per second") ||
		!strings.Contains(notes[1], "The clock starts") || !strings.HasSuffix(notes[1], again.Transcript) {
		t.Fatalf("lost the original explanation or current clarification: %q", notes)
	}
}

func TestReadoutInstructionExpiresAfterInitialRequest(t *testing.T) {
	e, _, _, _ := newAckHandoffTest(t)
	e.history = append(e.history, provider.Message{Role: provider.RoleSystem, Content: "后台任务结果：42元"})
	first := e.snapshotMessages(&Turn{Readout: "一共42元。"}, false)
	if !strings.Contains(first[len(first)-1].Content, "不得出现任何数字") {
		t.Fatal("the scripted readout and model could repeat the same amount")
	}
	for _, m := range e.snapshotMessages(&Turn{Transcript: "刚才多少钱？"}, false) {
		if strings.Contains(m.Content, "不得出现任何数字") {
			t.Fatal("a later repeat request inherited the initial readout restriction")
		}
	}
}

func TestRecoveryInstructionOnlyOnInterruptedCallerTurn(t *testing.T) {
	e, _, _, _ := newAckHandoffTest(t)
	e.tools = nil
	e.instr = "Use the saved voice instructions."
	followup := e.tracker.Begin("What does that term mean?", false)
	followup.interruption = &live.InterruptionContext{ItemID: "old", Draft: "Explain the next step."}
	e.commitTurn(followup)
	e.ensureUserRecorded(followup)
	// The fixture already has an unanswered caller turn, which history may
	// coalesce with this one. Preserve the entire recorded utterance.
	recorded := e.history[len(e.history)-1].Content
	if !strings.HasSuffix(recorded, followup.Transcript) || strings.Contains(recorded, recoveryPrefix) {
		t.Fatalf("unexpected recorded caller text: %q", recorded)
	}

	for _, tc := range []struct {
		name string
		turn *Turn
		want bool
	}{
		{"follow-up", followup, true},
		{"later caller", &Turn{Transcript: "A new question."}, false},
		{"tool result", &Turn{}, false},
		{"prefix warmup", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			msgs := e.snapshotMessages(tc.turn, false)
			count := 0
			for _, msg := range msgs {
				if strings.Contains(msg.Content, followupRecoveryInstruction) {
					count++
					if msg.Role != provider.RoleSystem {
						t.Fatal("resumption instruction lost its system role")
					}
				}
			}
			if (tc.want && count != 1) || (!tc.want && count != 0) {
				t.Fatalf("resumption instructions: got %d, active follow-up = %v", count, tc.want)
			}
			if !strings.Contains(msgs[0].Content, e.instr) {
				t.Fatal("recovery displaced the configured instructions")
			}
		})
	}
	if e.history[len(e.history)-1].Content != recorded {
		t.Fatal("provider instructions leaked into durable caller history")
	}
}

func TestInterruptedInvitationAfterAcknowledgmentIsNotOpenWork(t *testing.T) {
	for _, tc := range []struct {
		caller, draft string
		keep          bool
	}{
		{"好的，小翠。", "您还有哪儿想了解的？", false},
		{"嗯。", "您还有别的想了解的吗？", false},
		{"好。", "好的，您还有其他问题要问吗？", false},
		{"免赔额是什么意思？", "您还有别的想了解的吗？", true},
		{"我说怎么购买。", "您还有哪儿想了解的？", true},
		{"好的，小翠。", "您刚才问的免赔额，是您要自己承担的部分。", true},
	} {
		e, _, _, turn := coalescedQuote(t)
		e.opts.Cfg.Duplex.InterruptionRecovery = true
		turn.Transcript = tc.caller
		turn.AppendResponse(tc.draft)
		if got := e.interruptionSnapshot() != nil; got != tc.keep {
			t.Errorf("%q / %q: keep=%v", tc.caller, tc.draft, got)
		}
	}
}
