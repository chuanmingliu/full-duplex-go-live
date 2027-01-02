package duplex

import (
	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider/mock"
	"testing"
	"time"
)

func TestShortLaggingPrefixStaysOnOneStream(t *testing.T) {
	const phrase = "定损的时候我得自己拍照吗"
	opts := quoteConfig()
	rate := opts.Cfg.ClientRate
	c := newCollector(rate)
	asr := newTrailingASR(phrase)
	asr.partialLag = 5 * time.Millisecond
	asr.msPerRune = 300
	e := startEngine(t, opts, Deps{ASR: asr, LLM: mock.NewLLM(), Emit: c.emit})
	speak(e, rate, 820)
	pause(e, rate, 240)
	type state struct {
		partial string
		finals  int
		voiced  float64
	}
	ch := make(chan state, 1)
	e.post(func() {
		r := e.asrRun
		if r == nil {
			ch <- state{}
			return
		}
		ch <- state{r.lastText, e.earlyFinals, e.vad.ActiveMS() - r.activeAtChange}
	})
	if s := <-ch; s.partial != "定损" || s.finals != 0 || c.count(live.ExtSpeechStopped) != 0 {
		t.Fatalf("split a trailing partial: %+v", s)
	}
	speak(e, rate, 300*len([]rune(phrase))-520)
	pause(e, rate, 880)
	waitFor(t, "whole question", 2*time.Second, func() bool { return len(finalInputTranscripts(c)) > 0 })
	if got := finalInputTranscripts(c); len(got) != 1 || normalizeForCompare(got[0]) != phrase {
		t.Fatalf("final %q", got)
	}
	if c.count(live.ExtSpeechStopped) != 1 || asr.opened() < 2 {
		t.Fatalf("regular endpoint/early final lost")
	}
}

func TestShortLaggingPrefixBounds(t *testing.T) {
	if !laggingTopic("那续", 60) || laggingTopic("那行", 60) || laggingTopic("那好", 60) || laggingTopic("那续", 0) {
		t.Error("connector prefix confused with a completed response")
	}
	for _, text := range []string{"先不", "定损", "瓶盖"} {
		if !laggingTopic(text, 200) || laggingTopic(text, 80) {
			t.Errorf("wrong delay for %q", text)
		}
	}
	for _, text := range []string{"", "好", "确认", "没有", "好的", "可以", "继续", "多少", "多少钱", "能吗", "定损？", "OK", "三百万", "A股", "车损险", "报吧"} {
		if laggingTopic(text, 280) {
			t.Errorf("held an independent response %q", text)
		}
	}
}
