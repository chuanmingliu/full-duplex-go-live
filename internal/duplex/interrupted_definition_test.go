package duplex

import (
	"context"
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider/mock"
)

func TestInterruptedDefinition(t *testing.T) {
	for _, test := range []struct{ request, answer, after string }{
		{"免赔额呢？", "免赔额就是出险后按约定比例由您自己承担的那部分。", "交强险必须买，这是国家强制要求的。"},
		{"真空呢？", "真空是几乎没有物质的空间。", "杯盖能减少蒸发。"},
	} {
		cp := live.InterruptionContext{Request: test.request, Segment: test.answer}
		if got := interruptedDefinition(&cp, test.after); got != test.answer {
			t.Fatalf("lost %q, got %q", test.request, got)
		}
		if got := interruptedDefinition(&cp, test.answer); got != "" {
			t.Fatalf("replayed answered question: %q", got)
		}
	}
	for _, cp := range []live.InterruptionContext{
		{Request: "它呢？", Segment: "它是几乎没有物质的空间。"},
		{Request: "真空呢？", Segment: "杯盖是减少蒸发的部件。"},
		{Request: "真空呢？", Segment: "真空是几乎没有物质的空间。", Draft: "还需要说明传导。"},
		{Request: "真空呢？", Segment: "真空是几乎没有物质的空间。", Completed: "这已经讲过了。"},
		{Request: "真空呢？", Segment: "真空是几乎没有物质的"},
		{Request: "真空呢？", Segment: "真空是几乎没有物质的空间。还有其他问题吗？"},
		{Request: "真空和传导呢？", Segment: "真空和传导是不同的概念。"},
		{Request: "进度呢？", Segment: "进度是正在查询结果。"},
	} {
		if got := interruptedDefinition(&cp, ""); got != "" {
			t.Errorf("reused %q for %+v", got, cp)
		}
	}
}

// Replay the single outstanding checkpoint from an interrupted definition.
// A model request here would let an older comparison displace the answer.
func TestInterruptedDefinitionPlayback(t *testing.T) {
	opts := quoteConfig()
	opts.Cfg.Duplex.InterruptionRecovery = true
	opts.Cfg.Duplex.PhraseCache = false
	opts.Cfg.Duplex.PlaybackPaced = false
	opts.ClientRate = opts.Cfg.ClientRate
	c := newCollector(opts.ClientRate)
	model := &recordingLLM{inner: obligationModel{}}
	e := New(opts, Deps{LLM: model, TTS: &mock.TTS{MSPerRune: 3, ChunkMS: 20}, Emit: c.emit})
	defer e.Close()
	e.ctx = context.Background()
	e.wg.Add(1)
	go func() { defer e.wg.Done(); e.player.Run(&e.gen) }()

	const answer = "免赔额就是出险后按约定比例由您自己承担的那部分。"
	e.enqueueSpeech(live.InterruptionContext{ItemID: "item_7", Request: "免赔额呢？", Segment: answer})
	if !e.drainObligations() {
		t.Fatal("missing recovery")
	}
	waitFor(t, "definition playback", 2*time.Second, func() bool {
		e.runPosted()
		return !e.assistantHasFloor() && !e.obligations.pending()
	})
	if got := c.allOutput(); got != answer || len(model.requests()) != 0 {
		t.Fatalf("played %q, model calls %d", got, len(model.requests()))
	}
}
