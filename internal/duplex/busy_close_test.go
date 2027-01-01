package duplex

import (
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/focus"
	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider/mock"
)

const busyReplay = "啊？行，这会儿忙，这会儿忙，等会儿再跟你讲吧。好了啊。"

func TestBusyIntent(t *testing.T) {
	for _, s := range []string{busyReplay, "好的，我现在忙。", "我忙，晚点再说吧。", "有点忙，回头再聊。", "这会忙，等会儿再跟您说。"} {
		if !busyDismissal(s) {
			t.Errorf("missed %q", s)
		}
	}
	for _, s := range []string{"你现在忙吗？", "我不忙", "我忙吗", "我现在忙，先报个价", "我忙，等会儿", "现在忙，等一下再说", "现在忙？", "我忙，别挂", "你忙你的", "先别说再见", "我在忙，继续。", "我忙，先告诉我总价。", "我忙，等我一下。", "我现在忙，稍等。", "我现在忙，晚点给我回电话。"} {
		if busyDismissal(s) {
			t.Errorf("wrongly retired %q", s)
		}
	}
}
func TestBusyFinalClearsCutBeforeFarewell(t *testing.T) {
	e, _, task, _ := newAckHandoffTest(t)
	e.opts.Delegation = live.DelegationResponses
	e.opts.Cfg.Duplex.InterruptionRecovery = true
	e.opts.Cfg.Duplex.QuoteInterruptionRecovery = true
	e.deps.LLM = mock.NewLLM()
	e.deps.TTS = mock.NewTTS()
	e.enqueueSpeech(live.InterruptionContext{ItemID: "original", Request: "帮我解释一下车损险？"})
	e.pendingInterruption = &live.InterruptionContext{ItemID: "cut", Request: "只能两百万吗？"}
	d := &quoteDelivery{task: task, status: "interrupted"}
	e.tools.quoteDelivery = d
	e.tools.quoteRevision = &pendingQuoteRevision{ID: "pending"}
	e.startSpeculativeTurn(busyReplay)
	if !e.obligations.pending() || d.status != "interrupted" {
		t.Fatal("preview retired the quote")
	}
	e.onFinalTranscript(nil, busyReplay)
	turn := e.tracker.Current()
	if !turn.busyClose || e.tools.quoteRevision != nil || !turn.ackOnly || turn.interruption != nil || e.pendingInterruption != nil || e.obligations.pending() || d.status != "cancelled" || len(e.tools.tasks) > 0 {
		t.Fatalf("prior speech survived commit: %+v %v", e.obligations, d.status)
	}
	if e.interruptionSnapshot() != nil {
		t.Fatal("cut farewell became unfinished work")
	}
	if e.hangingUp() {
		t.Fatal("unexpected forced disconnect")
	}
}
func TestBusyListenerCannotSignOff(t *testing.T) {
	e, _ := newLateContinuationTest(t)
	e.userOpen = true
	e.asrRun = &asrRun{lastText: "这会儿忙"}
	c := &listenerCandidate{text: "好的，那您先忙。", expires: time.Now().Add(time.Second)}
	if e.listenerUnavailable(c) != "main_reply" {
		t.Fatal("listener may say goodbye")
	}
}
func TestSustainedSpeakerEvidence(t *testing.T) {
	a := focus.Attribution{Known: true, PrimaryMS: 500, Primary: 1, Coverage: 1}
	if !confirmedLongBarge(a) {
		t.Fatal("ignored sustained caller")
	}
	for _, v := range []focus.Attribution{{PrimaryMS: 500, Primary: 1, Coverage: 1}, {Known: true, PrimaryMS: 160, Primary: 1, Coverage: 1}, {Known: true, PrimaryMS: 500, Primary: 0.2, Others: 0.8, Coverage: 1}, {Known: true, PrimaryMS: 500, Primary: 1, Coverage: 0.3}} {
		if confirmedLongBarge(v) {
			t.Fatalf("unsafe evidence %+v", v)
		}
	}
}

func TestBusyReturnClarification(t *testing.T) {
	prev := &Turn{busyClose: true}
	for _, tc := range []struct {
		input string
		want  bool
	}{
		{"哎哎，轮子轮子。", true}, {"喂，地址地址", true}, {"那轮子怎么赔？", false}, {"哎哎，继续继续", false}, {"喂，不要不要。", false}, {"哎，报案报案。", false}, {"哎，轮子轮子？", false}, {"喂，轮胎怎么换。", false},
	} {
		cur := &Turn{Transcript: tc.input}
		if needsClarificationAfterClose(prev, cur) != tc.want || needsClarificationAfterClose(&Turn{}, cur) {
			t.Errorf("invalid reply to %s", tc.input)
		}
	}
}
