package duplex

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/audio"
	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/chuanmingliu/golive/internal/provider/mock"
	"github.com/chuanmingliu/golive/internal/tools"
)

type failedAckTTS struct {
	provider.TTS
	disconnect chan struct{}
}

type failedAckStream struct {
	provider.TTSStream
	disconnect chan struct{}
}

func (f failedAckTTS) Open(ctx context.Context, opts provider.TTSOptions) (provider.TTSStream, error) {
	stream, err := f.TTS.Open(ctx, opts)
	if err != nil {
		return nil, err
	}
	return failedAckStream{stream, f.disconnect}, nil
}

const failedAckText = "正在为您核算保费。"

func (s failedAckStream) Synthesize(ctx context.Context, text string) (<-chan provider.TTSChunk, error) {
	if text != failedAckText {
		return s.TTSStream.Synthesize(ctx, text)
	}
	ch := make(chan provider.TTSChunk, 2)
	pcm := make([]byte, audio.PCM16(s.SampleRate()).BytesForMS(106))
	for i := 1; i < len(pcm); i += 2 {
		pcm[i] = 0x20
	}
	ch <- provider.TTSChunk{PCM: pcm}
	go func() {
		defer close(ch)
		select {
		case <-s.disconnect:
			ch <- provider.TTSChunk{Err: io.ErrUnexpectedEOF}
		case <-ctx.Done():
		}
	}()
	return ch, nil
}

type delayedAckResult struct{ ready chan struct{} }

func (q delayedAckResult) Execute(ctx context.Context, _ tools.Tool, _ tools.Request) tools.Result {
	select {
	case <-q.ready:
		return tools.Result{Output: []byte(`{"status":"quote","total":3200,"default":true}`)}
	case <-ctx.Done():
		return tools.Result{Err: ctx.Err()}
	}
}

// A partial packet has already reached the caller when the connection
// drops. The next tool result must play without a new caller turn.
func TestQuoteResultAfterAckStreamFailure(t *testing.T) {
	opts := quoteConfig()
	opts.Cfg.Duplex.PhraseCache = false
	opts.Cfg.Tools[len(opts.Cfg.Tools)-1].Ack = failedAckText
	c := newCollector(opts.Cfg.ClientRate)
	voice := failedAckTTS{mock.NewTTS(), make(chan struct{})}
	q := delayedAckResult{make(chan struct{})}
	e := startQuoteEngine(t, opts, Deps{ASR: newTrailingASR(""), LLM: &quoteLLM{}, TTS: voice, Emit: c.emit}, q)
	e.post(func() {
		e.tools.quoteBrief = &tools.QuoteBrief{Plan: "saved", Default: map[string]any{"车损险": true}}
		e.onFinalTranscript(nil, "默认方案总价是多少？")
	})
	waitFor(t, "first acknowledgment audio", 3*time.Second, func() bool { return c.audioMS() > 0 })
	pipe := e.speech.Load()
	if pipe == nil || !pipe.turn.Scripted {
		t.Fatal("expected scripted acknowledgment")
	}
	close(voice.disconnect)
	awaitHandoffSignal(t, pipe.done)
	close(q.ready)
	waitFor(t, "spoken price after failed acknowledgment", 4*time.Second, func() bool {
		return strings.Contains(c.allOutput(), "三千二百元") && c.audioMS() > 106
	})
	if tm := pipe.turn.Timings(); tm.CompletedAt.IsZero() || tm.CompletedNaturally {
		t.Fatal("failed acknowledgment was not truncated")
	}
}
