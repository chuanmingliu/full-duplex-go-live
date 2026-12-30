package provider

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"
)

type gatedBackup struct {
	TTS
	gate chan struct{}
}

func (b *gatedBackup) Open(ctx context.Context, opts TTSOptions) (TTSStream, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-b.gate:
		return b.TTS.Open(ctx, opts)
	}
}

type coldChunkFailure struct{ TTS }
type coldChunkFailureStream struct{ TTSStream }

func (p *coldChunkFailure) Open(ctx context.Context, o TTSOptions) (TTSStream, error) {
	st, err := p.TTS.Open(ctx, o)
	if err != nil {
		return nil, err
	}
	return &coldChunkFailureStream{st}, nil
}
func (st *coldChunkFailureStream) Synthesize(ctx context.Context, text string) (<-chan TTSChunk, error) {
	ch := make(chan TTSChunk, 1)
	ch <- TTSChunk{Err: errors.New("first packet refused")}
	close(ch)
	return ch, nil
}

func TestFallbackColdOpening(t *testing.T) {
	for _, tc := range []string{"immediate failure", "first chunk failure", "cancel", "no delay to primary", "timeout"} {
		t.Run(tc, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			refused := errors.New("refused")
			primary := &fakeTTS{name: "primary", delays: [][]time.Duration{{time.Millisecond}}}
			called := make(chan struct{}, 1)
			primary.synthStart = func(context.Context, int) error {
				called <- struct{}{}
				if tc == "no delay to primary" || tc == "first chunk failure" {
					return nil
				}
				return refused
			}
			var main TTS = primary
			if tc == "first chunk failure" {
				main = &coldChunkFailure{primary}
				called <- struct{}{}
			}
			backup := &gatedBackup{TTS: secondVendor(time.Millisecond), gate: make(chan struct{})}
			stream, err := FallbackTTS(main, backup, time.Second, nil).Open(ctx, TTSOptions{})
			if err != nil {
				t.Fatal(err)
			}
			defer stream.Close()
			out, err := stream.Synthesize(WithUrgent(ctx), "您好。")
			if err != nil {
				t.Fatal(err)
			}
			select {
			case <-called:
			case <-time.After(time.Second):
				t.Fatal("primary did not start")
			}
			switch tc {
			case "cancel":
				cancel()
				select {
				case c, ok := <-out:
					if ok {
						t.Fatalf("aborted request emitted %+v", c)
					}
				case <-time.After(150 * time.Millisecond):
					t.Fatal("ignored cancellation")
				}
				return
			case "no delay to primary":
				from, _, err := heard(t, out)
				if err != nil || len(from) != 3 || from[0] != 0 {
					t.Fatalf("primary lost: %v %v", from, err)
				}
				return
			case "timeout":
				select {
				case c := <-out:
					if !errors.Is(c.Err, refused) {
						t.Fatalf("lost original error %v", c.Err)
					}
				case <-time.After(time.Second):
					t.Fatal("unbounded startup")
				}
				return
			}
			select {
			case c := <-out:
				t.Fatalf("gave up while backup still opening: %+v", c)
			case <-time.After(35 * time.Millisecond):
			}
			close(backup.gate)
			from, _, err := heard(t, out)
			if err != nil || len(from) != 3 || from[0] != 10 {
				t.Fatalf("backup lost: %v %v", from, err)
			}
		})
	}
}

// The fallback logs its claim synchronously, before returning from ask.
// Cancel the first segment at that boundary without depending on scheduling.
type cancelAtFallbackClaim func()

func (cancel cancelAtFallbackClaim) Write(p []byte) (int, error) {
	cancel()
	return len(p), nil
}

func TestFallbackCancelAfterClaim(t *testing.T) {
	for _, failure := range []string{"start", "chunk"} {
		t.Run(failure, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var primary TTS = &fakeTTS{
				synthErr: []error{errors.New("refused")},
				delays:   [][]time.Duration{{0, time.Second}},
			}
			if failure == "chunk" {
				primary = &coldChunkFailure{primary}
			}
			log := slog.New(slog.NewTextHandler(cancelAtFallbackClaim(cancel), nil))
			backup := secondVendor(time.Second, time.Millisecond)
			stream, err := FallbackTTS(primary, backup, 100*time.Millisecond, log).Open(context.Background(), TTSOptions{})
			if err != nil {
				t.Fatal(err)
			}
			defer stream.Close()
			out, err := stream.Synthesize(WithUrgent(ctx), "第一句。")
			if err != nil {
				t.Fatal(err)
			}
			select {
			case c, ok := <-out:
				if ok || ctx.Err() == nil {
					t.Fatalf("cancelled segment emitted %+v", c)
				}
			case <-time.After(time.Second):
				t.Fatal("cancellation did not end the segment")
			}
			s := stream.(*fallbackStream)
			deadline := time.Now().Add(time.Second)
			for {
				s.mu.Lock()
				busy, asked := s.busy, s.asked
				s.mu.Unlock()
				if asked != 1 {
					t.Fatalf("claims = %d, want 1", asked)
				}
				if !busy {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("cancelled segment kept the backup busy")
				}
				time.Sleep(time.Millisecond)
			}
			out, err = stream.Synthesize(WithUrgent(context.Background()), "下一句。")
			if err != nil {
				t.Fatal(err)
			}
			from, _, err := heard(t, out)
			if err != nil || len(from) != 3 || from[0] != 10 {
				t.Fatalf("next segment lost backup: %v %v", from, err)
			}
		})
	}
}
