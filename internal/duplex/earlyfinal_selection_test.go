package duplex

import (
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider/mock"
)

// The intermediate pause is long enough for an early ASR final but shorter
// than the ordinary endpoint. Keep the same stream through the selection.
func TestEarlyFinalKeepsSelectionOnOneStream(t *testing.T) {
	const words = "三项都按共享保额加上"
	opts := quoteConfig()
	rate := opts.Cfg.ClientRate
	c := newCollector(rate)
	asr := newTrailingASR(words)
	asr.partialLag = 5 * time.Millisecond
	e := startEngine(t, opts, Deps{ASR: asr, LLM: mock.NewLLM(), Emit: c.emit})
	speak(e, rate, 660)
	pause(e, rate, 200)
	type snapshot struct {
		text   string
		splits int
	}
	state := make(chan snapshot, 1)
	e.post(func() {
		var text string
		if e.asrRun != nil {
			text = e.asrRun.lastText
		}
		state <- snapshot{text, e.earlyFinals}
	})
	prefix := <-state
	if prefix.text != "三项都按" || prefix.splits != 0 || c.count(live.ExtSpeechStopped) != 0 {
		t.Fatalf("split before choice: %+v streams=%d", prefix, asr.opened())
	}
	speak(e, rate, 1060)
	pause(e, rate, 860)
	waitFor(t, "complete selection", 2*time.Second, func() bool { return len(finalInputTranscripts(c)) > 0 })
	if got := finalInputTranscripts(c); len(got) != 1 || normalizeForCompare(got[0]) != words {
		t.Fatalf("final transcripts=%q", got)
	}
	if asr.opened() < 2 {
		t.Fatal("complete selection lost the usual early final")
	}
}

func TestEarlyFinalSelectionBoundary(t *testing.T) {
	for _, text := range []string{"三项，都按。", "乘客险改成", "保额调整到", "都按照", "两项统一按共享保", "司机险换成"} {
		if !selectionInProgress(text) {
			t.Errorf("premature close on %q", text)
		}
	}
	for _, text := range []string{"", "三项都按共享保额加上", "三者险改成三百万。", "怎么按", "这两项都按？", "免赔额是什么意思？", "重新报个总价。", "就这样", "就按刚才的方案", "先不调整"} {
		if selectionInProgress(text) {
			t.Errorf("delayed ordinary input %q", text)
		}
	}
}

// A caller might stop after the verb. The normal endpoint must still finish
// the turn and release exactly the recognized text without inferring a value.
func TestEarlyFinalSelectionWithoutValue(t *testing.T) {
	const fragment = "三者险改成"
	opts := quoteConfig()
	rate := opts.Cfg.ClientRate
	c := newCollector(rate)
	asr := newTrailingASR(fragment)
	asr.partialLag = 5 * time.Millisecond
	e := startEngine(t, opts, Deps{ASR: asr, LLM: mock.NewLLM(), Emit: c.emit})
	speak(e, rate, 900)
	pause(e, rate, 1200)
	waitFor(t, "normal endpoint", 2*time.Second, func() bool { return len(finalInputTranscripts(c)) > 0 })
	if got := finalInputTranscripts(c); len(got) != 1 || normalizeForCompare(got[0]) != fragment || c.count(live.ExtSpeechStopped) != 1 {
		t.Fatalf("actual final transcripts=%q", got)
	}
}
