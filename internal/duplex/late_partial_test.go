package duplex

import (
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/audio"
	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/chuanmingliu/golive/internal/tools"
)

func TestLatePartialIsPreparationOnly(t *testing.T) {
	now := time.Now()
	r := asrRun{lastText: "玻璃", changedAt: now.Add(-time.Second)}
	r.notePreview("玻璃碎了能赔吗？", now)
	if got := r.preparationText(now, 50); got != "玻璃碎了能赔吗？" {
		t.Fatal(got)
	}
	r.notePreview("我还想", now)
	if got := r.preparationText(now, 50); got != "" {
		t.Fatal("prepared a stale guess", got)
	}
	if r.lastText != "玻璃" || r.prefix != "" || r.finalSeen {
		t.Fatal("late partial was treated as a final")
	}
	r.notePreview("重新给我报价。", now)
	r.notePreview("重新给我报价。", now.Add(10*time.Millisecond))
	if r.previewAt != now || r.preparationText(now, 80) != "" {
		t.Fatal("unstable partial")
	}
}

// Inject the post-CloseSend ASR partial and the two adjacent VAD decisions,
// using the normal engine dispatch paths and mock LLM/TTS. No real services.
func TestLatePartialNextUtterance(t *testing.T) {
	for _, final := range []string{"", "四百万可以吗？", "不要改。"} {
		name := map[string]string{"": "new_utterance_without_final", "四百万可以吗？": "matching_final", "不要改。": "corrected_final"}[final]
		t.Run(name, func(t *testing.T) {
			e, _ := newLateContinuationTest(t)
			e.opts.Cfg.Duplex.Opener = false
			e.opts.Cfg.Duplex.InterruptionRecovery = true
			e.tools = &toolState{byName: map[string]tools.Tool{"quote_total": {Name: "quote_total"}}}
			prompt := e.tracker.Begin("调整方案。", false)
			e.commitTurn(prompt)
			e.completePlayback(closeReceipt(prompt, "需要修改三者险吗？", false), false)

			if !e.awaitingReply {
				t.Fatal("question failed to reserve floor")
			}
			e.handleDecision(audio.Decision{Kind: audio.DecisionStarted, StartMS: 1000, ActiveMS: 240})
			early := &asrRun{id: 1, itemID: "user_1", sendDone: true, sendDoneAt: time.Now(), stream: &silentASRStream{results: make(chan provider.ASRResult)}}
			e.earlyRun = early
			e.asrRun = &asrRun{id: 2, itemID: "user_1", continuation: true, activeAtOpen: e.vad.ActiveMS(), stream: &silentASRStream{results: make(chan provider.ASRResult)}}
			e.onASREvent(asrEvent{run: 1, res: provider.ASRResult{Text: "四百万可以吗？"}})
			spec := e.liveSpeculation()
			if spec == nil {
				t.Fatal("preview did not reach speculative path")
			}
			if early.lastText != "" || early.finalSeen || spec.Committed() || !e.awaitingReply {
				t.Fatal("bad setup")
			}
			e.handleDecision(audio.Decision{Kind: audio.DecisionStopped, StartMS: 1000, EndMS: 2000, ActiveMS: e.asrRun.activeAtOpen, SilenceMS: 380})
			if e.asrRun != early || e.liveSpeculation() != spec || !e.awaitingReply {
				t.Fatal("unexpected close state")
			}
			if final != "" {
				e.onASREvent(asrEvent{run: 1, res: provider.ASRResult{Text: final, Final: true}})
			}
			e.handleDecision(audio.Decision{Kind: audio.DecisionStarted, StartMS: 2500, ActiveMS: 240})
			t.Logf("final=%q last_hypothesis=%q preview=%q committed=%v last_committed_is_preview=%v waiting=%v", final, early.lastText, spec.Transcript, spec.Committed(), e.lastCommitted == spec, e.awaitingReply)
			switch final {
			case "":
				if !spec.Dead() || spec.Committed() || e.lastCommitted != prompt || !e.awaitingReply {
					t.Error("next speech onset committed a private ASR preview and released the caller's floor without a final")
				}
			case "四百万可以吗？":
				if !spec.Committed() || e.lastCommitted != spec || e.awaitingReply {
					t.Error("matching final did not commit")
				}
			default:
				if spec.Committed() || e.lastCommitted == spec || e.lastCommitted.Transcript != final || e.awaitingReply {
					t.Errorf("corrected final ignored: %q", e.lastCommitted.Transcript)
				}
			}
		})
	}
}

func TestLatePartialRequiresIndependentEvidence(t *testing.T) {
	r := &asrRun{lastText: "三百万。", previewText: "四百万？"}
	if !r.onlyPreview("四百万。") || r.onlyPreview("三百万") {
		t.Fatal("distinction between a private preview and the regular transcript was lost")
	}
	r.lastText = "四百万。"
	if r.onlyPreview("四百万？") {
		t.Fatal("regular hypothesis matched the preview")
	}
}
