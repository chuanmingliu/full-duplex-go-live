package duplex

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/provider/mock"
)

func TestCombinedSegmentsPreserveClauseBoundaries(t *testing.T) {
	cases := []struct {
		name, raw, filtered string
		want                []string
	}{
		{"short points and inner comma", `{"1":"经度分东西","2":"纬度分南北，","3":"北纬在北，南纬在南。"}`, "",
			[]string{"经度分东西，", "纬度分南北，", "北纬在北，南纬在南。"}},
		{"spacing", `{"1":"Heat travels by contact","2":"a vacuum slows conduction.","3":"The lid limits evaporation."}`, "",
			[]string{"Heat travels by contact, ", "a vacuum slows conduction. ", "The lid limits evaporation."}},
		{"guard removed tail", `{"1":"经度分东西。","2":"纬度分南北。","3":"请点击链接。"}`, "经度分东西。纬度分南北。",
			[]string{"经度分东西。", "纬度分南北。"}},
		{"guard replaced tail", `{"1":"经度分东西。","2":"纬度分南北。","3":"请点击链接。"}`, "经度分东西。纬度分南北。到这里。",
			[]string{"经度分东西。", "纬度分南北。", "到这里。"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, turn := groupedQuestions(t)
			text := turn.combinedText(tc.raw)
			if text == "" {
				t.Fatal("unexpected rejection")
			}
			if tc.filtered != "" {
				text = tc.filtered
			}
			pipe := &speechPipe{turn: turn, in: make(chan speechInput, 8), ctx: context.Background()}
			pipe.pushCombined(text)
			pipe.Close()
			var got []string
			for item := range pipe.in {
				got = append(got, item.text)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("TTS inputs %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCombinedSegmentsSynthesizedAsSeparatePoints(t *testing.T) {
	e, turn := groupedQuestions(t)
	tts := &countingTTS{inner: mock.NewTTS()}
	e.deps.TTS = tts
	e.opts.Cfg.Duplex.PhraseCache = false
	e.opts.Cfg.Duplex.StreamFirstChunkChars = 3
	e.opts.Cfg.Duplex.StreamMinChunkChars = 24
	text := turn.combinedText(`{"1":"热量从高温处，传向低温处。","2":"真空减少传导，","3":"杯盖减少蒸发。"}`)
	pipe := e.newSpeechPipe(turn, false)
	defer pipe.Abort()
	pipe.pushCombined(text)
	pipe.Close()
	select {
	case <-pipe.done:
	case <-time.After(3 * time.Second):
		t.Fatal("speech pipe blocked")
	}
	want := []string{"热量从高温处，传向低温处。", "真空减少传导，", "杯盖减少蒸发。"}
	if got := tts.synthesized(); !slices.Equal(got, want) {
		t.Fatalf("synthesized %q, want %q", got, want)
	}
}
