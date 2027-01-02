package duplex

import (
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider/mock"
	"github.com/chuanmingliu/golive/internal/tools"
)

func TestQuestionYieldsToCaller(t *testing.T) {
	for _, tc := range []struct {
		spoken           string
		cut, stale, want bool
	}{
		{"能调，您想调到多少？", false, false, true},
		{"您想调到多少。", false, false, true},
		{"我按原计划继续，可以吗？", false, false, true},
		{"Which example should I use?", false, false, true},
		{"什么是真空？气体很少的空间。", false, false, false},
		{"这是一个例子。", false, false, false},
		{"您想调到多少？", true, false, false},
		{"请问哪种？", false, true, false},
	} {
		t.Run(tc.spoken, func(t *testing.T) {
			e, _, _, _ := newAckHandoffTest(t)
			e.opts.Delegation = live.DelegationResponses
			e.deps.LLM = mock.NewLLM()
			e.opts.Cfg.Duplex.InterruptionRecovery = true
			turn := e.beginCallerTurn("这个能调吗？", false)
			e.commitTurn(turn)
			if tc.stale {
				e.commitTurn(e.beginCallerTurn("别调了。", false))
			}
			e.enqueueSpeech(live.InterruptionContext{ItemID: "prior", Request: "为什么保温？", Segment: "杯盖减少散热。"})
			e.postPlaybackCompletion(closeReceipt(turn, tc.spoken, tc.cut).report, tc.cut)
			if e.deferredSpeechBlocked() != tc.want {
				t.Fatal("wrong decision before the completion was processed")
			}
			e.runPosted()
			if e.awaitingReply != tc.want {
				t.Fatalf("wait after receipt=%v", e.awaitingReply)
			}
			if !tc.want {
				return
			}
			for i := 0; i < 4; i++ {
				e.drainDeferred()
			}
			if e.tracker.Current() != turn || !e.obligations.pending() {
				t.Fatal("old answer took the floor or was discarded")
			}
			// No general obligation to block the asynchronous result here.
			saved := e.obligations
			e.obligations = obligationQueue{}
			e.tools.deliveries = []taskDelivery{{task: &tools.Task{ID: "ready", Tool: tools.Tool{Name: "lookup"}}}}
			e.maybeDeliver()
			if len(e.tools.deliveries) != 1 {
				t.Fatal("ready result took the caller's floor")
			}
			e.tools.deliveries = nil
			e.obligations = saved
			tentative := e.beginCallerTurn("对", true)
			if !e.deferredSpeechBlocked() {
				t.Fatal("speculation released the wait")
			}
			e.commitTurn(tentative)
			if e.deferredSpeechBlocked() || !e.obligations.pending() {
				t.Fatal("short reply failed to release the wait or discarded independent work")
			}
			e.vetoTurn(tentative)
			if !e.deferredSpeechBlocked() {
				t.Fatal("vetoed speaker cancelled the wait")
			}
			e.commitTurn(e.beginCallerTurn("继续。", false))
			if e.deferredSpeechBlocked() {
				t.Fatal("confirmed caller cannot continue")
			}
		})
	}
}

func TestNewScopeRetiresOnlyPriorReadout(t *testing.T) {
	e, _, _, _ := newAckHandoffTest(t)
	e.opts.Cfg.Duplex.QuoteInterruptionRecovery = true
	d := &quoteDelivery{status: "interrupted", sections: []quoteSection{{ID: 3, Selected: true, Text: "乘客险和司机险各保两万，保费分别为十元和五元。"}}}
	e.tools.quoteDelivery = d
	e.enqueueSpeech(live.InterruptionContext{ItemID: "general", Request: "为什么要买乘客险？", Segment: "乘客险和司机险的区别是适用对象。"})
	e.enqueueSpeech(live.InterruptionContext{ItemID: "old", Request: "按原计划算。", Segment: "乘客险和司机险各保两万，", Draft: "保费分别为十元和五元。"})
	e.retireInactiveReadouts()
	if len(e.obligations.stack) != 2 {
		t.Fatal("discarded unfinished readout")
	}
	d.status = "paused"
	e.tools.quoteRevision = &pendingQuoteRevision{ID: "revision-1", ResumeBreakdown: true}
	e.retireInactiveReadouts()
	if len(e.obligations.stack) != 1 || e.obligations.next().checkpoint.ItemID != "general" || d.sections[0].Complete || !e.tools.quoteRevision.ResumeBreakdown {
		t.Fatal("failed to retire only stale readout, retaining revised scope")
	}
}

func TestOptionalInvitationIsNotAnUnfinishedAnswer(t *testing.T) {
	for _, tc := range []struct {
		body, tail string
		skip       bool
	}{
		{"真空里的气体很少。", "需要我举个例子吗？", true},
		{"Evaporation removes heat.", "Would you like an example?", true},
		{"真空里的气体很少。", "杯盖还能减少蒸发。需要我举个例子吗？", false},
		{"真空里的气体很少，", "需要我举个例子吗？", false},
		{"真空里的气体很少。", "您选哪一种？", false},
		{"好的。", "您还有什么问题吗？", false},
	} {
		cp := &live.InterruptionContext{Completed: tc.body, Segment: tc.tail}
		if onlyInvitationRemains(cp) != tc.skip {
			t.Error(tc)
		}
	}
}

func TestQuestionYieldsEvenDuringSilence(t *testing.T) {
	e := newSilenceRuleEngine(t)
	enableTestSilence(e)
	e.awaitingReply = true
	e.tools.silence.due = time.Now().Add(-time.Second)
	e.maybeSilenceReaction(time.Now())
	if e.tools.silence.attempts != 0 || !e.tools.silence.due.IsZero() {
		t.Fatal("silence reminder spoke before the caller answered")
	}
}

func TestQuestionYieldsToBufferedOpeningReply(t *testing.T) {
	e, _, llm := openingEngine(t, true, mock.NewTTS())
	e.SayOpening("您想了解什么？")
	e.post(func() { e.onFinalTranscript(nil, "我想先了解一下车损险。") })
	waitFor(t, "response to buffered caller", 5*time.Second, func() bool { return len(llm.requests()) > 0 })
	for _, m := range llm.requests()[0].Messages {
		if m.Role == "user" && m.Content == "我想先了解一下车损险。" {
			return
		}
	}
	t.Fatal("question lost the caller's early reply")
}

func TestReceiptUsesHeardProgressOnly(t *testing.T) {
	for _, tc := range []struct {
		input, heard string
		cut, want    bool
	}{
		{"重新报价吧。", "我现在为您核算保费。", false, true},
		{"按默认方案报个价。", "我按这份方案为您报价。", false, true},
		{"请帮我计算保费。", "我现在为您核算保费。", true, false},
		{"重新报价。", "好的。", false, false},
		{"重新报价。", "我现在为您核算保费？", false, false},
		{"重新报价，顺便解释一下保额。", "我现在为您核算保费。", false, false},
		{"重新报价，怎么买？", "我现在为您核算保费。", false, false},
	} {
		t.Run(tc.input, func(t *testing.T) {
			e, _, task, p := newAckHandoffTest(t)
			e.opts.Cfg.Duplex.InterruptionRecovery = true
			p.generatedAck, p.asyncSubmitted, p.server, p.scripted = true, true, true, ""
			p.calls[0].Name, task.Tool.Name, task.Request.CallID = "quote_total", "quote_total", p.calls[0].ID
			p.turn.Transcript = tc.input
			p.turn.AppendResponse("我现在为您核算保费。")
			if e.submissionAlreadyAnnounced(p) {
				t.Fatal("draft became proof of speech")
			}
			e.completePlayback(closeReceipt(p.turn, tc.heard, tc.cut), false)
			if e.submissionAlreadyAnnounced(p) != tc.want {
				t.Fatalf("wrong progress decision for %q", tc.heard)
			}
			p.scripted = "固定提示"
			if e.submissionAlreadyAnnounced(p) {
				t.Fatal("configured script replaced")
			}
			p.scripted, task.Request.CallID = "", "other"
			if e.submissionAlreadyAnnounced(p) {
				t.Fatal("unrelated task covered")
			}
		})
	}
}
