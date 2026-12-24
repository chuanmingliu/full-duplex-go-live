package duplex

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/chuanmingliu/golive/internal/provider/mock"
	"github.com/chuanmingliu/golive/internal/tools"
)

func TestFillerReleaseAndTemplateBackbone(t *testing.T) {
	for _, kind := range []string{"ready", "late", "expired", "model_error", "tts_error", "revised", "silence", "main_ready"} {
		t.Run(kind, func(t *testing.T) {
			cfg := testConfig()
			cfg.Duplex.Opener = true
			cfg.Duplex.OpenerPhrases = []string{"好的，"}
			cfg.Duplex.OpenerQuestionPhrases = cfg.Duplex.OpenerPhrases
			rec := newCollector(cfg.ClientRate)
			e := New(Options{Cfg: cfg, ClientRate: cfg.ClientRate}, Deps{Emit: rec.emit})
			pcm := make([]byte, 640)
			for i := 1; i < len(pcm); i += 2 {
				pcm[i] = 20
			}
			Phrases().Put(e.phraseKey("好的，"), PhraseAudio{PCM: pcm, Rate: cfg.ClientRate})
			defer Phrases().Reset()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			e.fillerConfig.Enabled = true
			c := &fillerCandidate{id: "opener_ai_test", text: "听清了。", hypothesis: "配个二十万", ctx: ctx, cancel: cancel, frames: make(chan []byte, 2)}
			e.filler = c
			turn := e.tracker.Begin(c.hypothesis, false)
			switch kind {
			case "ready":
				c.frames <- pcm // The TTS tail is still outstanding.
			case "expired":
				cancel()
			case "model_error", "tts_error":
				c.failure = kind
			case "revised":
				c.text = "二十万，对吧。"
				c.frames <- pcm
				turn.Transcript = "改成十万"
			case "silence":
				c.failure = "model_silence"
			case "main_ready":
				turn.MarkFirstAudio()
			}
			e.sayOpener(turn)
			want := "好的，"
			if kind == "ready" {
				want = c.text
			}
			if kind == "silence" || kind == "main_ready" {
				want = ""
			}
			if turn.Opened != want {
				t.Fatalf("opened with %q, want %q", turn.Opened, want)
			}
			if kind == "ready" {
				if len(e.player.queue) != 2 || e.player.queue[1].openerSource != "generated" || e.player.queue[1].filler != c {
					t.Fatal("first PCM wasn't admitted with its synthesis stream")
				}
			} else if want != "" && (ctx.Err() == nil || e.player.queue[1].openerSource != "template") {
				t.Fatal("fallback failed to retire the candidate and use cached audio")
			}
		})
	}
}

func TestFillerUsesPanelPromptAndDedicatedSynthesis(t *testing.T) {
	cfg := testConfig()
	cfg.Duplex.Opener = false // Enabling the panel service alone supports this profile.
	rec := newCollector(cfg.ClientRate)
	llm := &listenerFixtureLLM{reply: "明白了。"}
	main, side := mock.NewTTS(), mock.NewTTS()
	e := New(Options{Cfg: cfg, ClientRate: cfg.ClientRate}, Deps{LLM: llm, TTS: main, ListenerTTS: side, Emit: rec.emit})
	e.ctx, e.cancel = context.WithCancel(context.Background())
	defer e.cancel()
	e.fillerConfig = tools.BackchannelService{Enabled: true, Prompt: "Only open the next reply.", Version: 4}
	e.userOpen = true
	e.asrRun = &asrRun{lastText: "配个二十万"}
	e.history = []provider.Message{{Role: provider.RoleUser, Content: "司机和乘客医保外"}}
	e.prepareFiller()
	e.wg.Wait()
	e.runPosted()
	if len(llm.request.Messages) != 3 || llm.request.Messages[0].Content != e.fillerConfig.Prompt || side.Opens() != 1 || main.Opens() != 0 {
		t.Fatalf("wrong prompt or TTS routing")
	}
	if len(rec.audio) != 0 {
		t.Fatal("played before caller stopped")
	}
	if rec.find(func(v any) bool {
		ev, ok := v.(live.BackchannelStageEvent)
		return ok && ev.Role == "opener" && ev.ConfigVersion == 4 && ev.Stage == "audio_ready"
	}) == nil {
		t.Fatal("missing first PCM event")
	}
	e.userOpen = false
	turn := e.tracker.Begin("配个二十万", false)
	if !e.useFiller(turn, false) {
		t.Fatal("ready filler was not selected")
	}
	go e.player.Run(&e.gen)
	defer e.player.Close()
	until := time.Now().Add(time.Second)
	for time.Now().Before(until) {
		if rec.find(func(v any) bool {
			ev, ok := v.(live.BackchannelStageEvent)
			return ok && ev.Role == "opener" && ev.Stage == "playback_end" && ev.TurnID == turn.ID
		}) != nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("missing opener playback boundary")
}

func TestFillerHypothesisReuse(t *testing.T) {
	for _, tc := range []struct {
		phrase, partial, final string
		want                   bool
	}{
		{"听到了", "司机和乘", "司机和乘客医保外", true},
		{"好的，我听到了。", "配个二", "配个二十万", true},
		{"二十万，对吧。", "配个二十万", "配个二十万每座", false},
		{"明白了。", "配个二十万", "改成十万", true},
		{"听到了。", "配个十二万", "配个二十万", true},
		{"十二万。", "配个十二万", "配个二十万", false},
		{"司机医保外。", "司机医保外", "司机医保外。", true},
	} {
		c := fillerCandidate{text: tc.phrase, hypothesis: tc.partial}
		if c.matches(tc.final, false) != tc.want {
			t.Errorf("%q for %q → %q", tc.phrase, tc.partial, tc.final)
		}
	}
}

func TestFillerStalledTailYieldsToMainAudio(t *testing.T) {
	cfg := testConfig()
	cfg.Duplex.PlaybackPaced = false
	rec := newCollector(cfg.ClientRate)
	e := New(Options{Cfg: cfg, ClientRate: cfg.ClientRate}, Deps{Emit: rec.emit})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	turn := e.tracker.Begin("配个二十万", false)
	c := &fillerCandidate{id: "opener_ai_stall", text: "明白了", hypothesis: turn.Transcript, frames: make(chan []byte, 1), ctx: ctx, cancel: cancel}
	c.frames <- make([]byte, 640)
	e.filler = c
	if !e.useFiller(turn, false) {
		t.Fatal("first frame wasn't accepted")
	}
	main := Segment{Gen: turn.Generation, TurnID: turn.ID, owner: turn, Revision: turn.Revision, Kind: SegBegin, Text: "请确认。", content: true}
	e.player.Enqueue(main)
	main.Kind = SegAudio
	main.PCM = make([]byte, 640)
	e.player.Enqueue(main)
	go e.player.Run(&e.gen)
	defer e.player.Close()
	until := time.Now().Add(time.Second)
	for time.Now().Before(until) {
		if rec.find(func(v any) bool {
			ev, ok := v.(live.OutputAudioDelta)
			return ok && ev.ItemID == turn.ID && ev.OpenerSource == ""
		}) != nil {
			if ctx.Err() == nil {
				t.Fatal("stalled filler synthesis remained active")
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("stalled filler blocked main reply")
}

func TestFillerFallbackUsesWarmedVoiceAcrossClientRates(t *testing.T) {
	cfg := testConfig()
	cfg.ClientRate = 24000
	cfg.Duplex.TTSNativeRate = true
	cfg.Duplex.Opener = false
	cfg.Duplex.OpenerPhrases = []string{"好的，"}
	rec := newCollector(16000)
	e := New(Options{Cfg: cfg, ClientRate: 16000}, Deps{Emit: rec.emit})
	e.fillerConfig.Enabled = true
	key := e.phraseKey("好的，")
	key.Rate = 24000
	Phrases().Put(key, PhraseAudio{PCM: make([]byte, 960), Rate: 24000})
	defer Phrases().Reset()
	turn := e.tracker.Begin("配个二十万", false)
	e.sayOpener(turn)
	if turn.Opened != "好的，" || len(e.player.queue) < 2 || e.player.queue[1].openerSource != "template" {
		t.Fatal("missing template fallback at negotiated media rate")
	}
}

type offlineFillerLLM struct{}

func (offlineFillerLLM) Name() string { return "offline-filler" }
func (offlineFillerLLM) Stream(context.Context, provider.LLMRequest) (<-chan provider.LLMDelta, error) {
	return nil, errors.New("model connection closed")
}

func TestOfflineFillerModelActuallyFallsBack(t *testing.T) {
	cfg := testConfig()
	cfg.Duplex.OpenerPhrases = []string{"好的，"}
	rec := newCollector(cfg.ClientRate)
	e := New(Options{Cfg: cfg, ClientRate: cfg.ClientRate}, Deps{LLM: offlineFillerLLM{}, TTS: mock.NewTTS(), Emit: rec.emit})
	e.ctx, e.cancel = context.WithCancel(context.Background())
	defer e.cancel()
	Phrases().Put(e.phraseKey("好的，"), PhraseAudio{PCM: make([]byte, 640), Rate: cfg.ClientRate})
	defer Phrases().Reset()
	e.fillerConfig.Enabled = true
	e.userOpen = true
	e.asrRun = &asrRun{lastText: "司机和乘客医保外"}
	e.prepareFiller()
	e.wg.Wait()
	e.runPosted()
	if e.filler == nil || e.filler.failure != "model_error" {
		t.Fatal("provider failure didn't retire the generation")
	}
	e.userOpen = false
	turn := e.tracker.Begin(e.asrRun.lastText, false)
	e.sayOpener(turn)
	if turn.Opened != "好的，" || len(e.player.queue) < 2 || e.player.queue[1].openerSource != "template" {
		t.Fatal("provider failure didn't select cached template")
	}
}

func TestFillerThoughtComplete(t *testing.T) {
	for _, words := range []string{"司机乘客医保外。", "配个二十。", "那个", "然后", "配个二十万然后"} {
		if fillerThoughtComplete(words) {
			t.Errorf("early opener on unfinished %q", words)
		}
	}
	for _, words := range []string{"配个二十万。", "配个20万", "司机乘客医保外，配个二十万。", "还要多少钱？"} {
		if !fillerThoughtComplete(words) {
			t.Errorf("missed complete %q", words)
		}
	}
}

func TestEarlyFillerPreservesSilenceAtTheRealBoundary(t *testing.T) {
	cfg := testConfig()
	e := New(Options{Cfg: cfg, ClientRate: cfg.ClientRate}, Deps{Emit: func(any) {}})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	turn := e.tracker.Begin("配个二十万", true)
	c := &fillerCandidate{hypothesis: turn.Transcript, ctx: ctx, cancel: cancel, failure: "model_silence"}
	e.userOpen, e.filler = true, c
	if !e.useFiller(turn, true) || e.filler != c {
		t.Fatal("early pause lost the model's silence decision")
	}
	e.userOpen = false
	if !e.useFiller(turn, false) || e.filler != nil || turn.Opened != "" {
		t.Fatal("the normal boundary should retire the silent candidate without playing a template")
	}
}

func TestEarlyFillerOnlyReleasesTheOpenerOnACompleteRequest(t *testing.T) {
	for _, phrase := range []string{"配个二十万", "司机乘客医保外"} {
		t.Run(phrase, func(t *testing.T) {
			opts := earlyFinalConfig(120).opts
			opts.Cfg.Duplex.FillerEarlyReleaseMS = 220
			opts.Cfg.VAD.MinSilenceMS = 900
			opts.Cfg.Duplex.OpenerPhrases = []string{"好的，"}
			opts.Cfg.Duplex.OpenerQuestionPhrases = opts.Cfg.Duplex.OpenerPhrases
			rate := opts.Cfg.ClientRate
			rec := newCollector(rate)
			asr := newTrailingASR(phrase)
			asr.fullStop = true
			asr.finalDelay = 15 * time.Millisecond
			e := startEngine(t, opts, Deps{ASR: asr, Emit: rec.emit})
			ready := make(chan struct{})
			e.post(func() {
				e.fillerConfig.Enabled = true
				Phrases().Put(e.phraseKey("好的，"), PhraseAudio{PCM: make([]byte, rate/5), Rate: rate})
				close(ready)
			})
			<-ready
			t.Cleanup(Phrases().Reset)
			speak(e, rate, len([]rune(phrase))*150+100)
			pause(e, rate, 550)
			if rec.count(live.ExtSpeechStopped) != 0 || rec.count(live.ServerDelegationCreated) != 0 {
				t.Fatal("early opener committed the caller's turn")
			}
			wantAudio := phrase == "配个二十万"
			if gotAudio := rec.audioMS() > 0; gotAudio != wantAudio {
				t.Fatalf("heard early audio = %v, want %v for %q", gotAudio, wantAudio, phrase)
			}
		})
	}
}

func TestRecentListenerPlaybackSuppressesBothOpenerBoundaries(t *testing.T) {
	cfg := testConfig()
	e := New(Options{Cfg: cfg, ClientRate: cfg.ClientRate}, Deps{Emit: func(any) {}})
	e.fillerConfig.Enabled = true
	e.userSince = time.Now().Add(-time.Second)
	e.lastListenerAudioEnd = time.Now()
	turn := e.tracker.Begin("配个二十万", false)
	e.sayOpenerAtPause(turn, true)
	if !turn.openerCoveredByListener {
		t.Fatal("early release missed the played listener audio")
	}
	e.lastListenerAudioEnd = time.Now().Add(-time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.filler = &fillerCandidate{id: "late", ctx: ctx, cancel: cancel}
	e.sayOpener(turn)
	if e.filler != nil || turn.Opened != "" {
		t.Fatal("ordinary boundary reopened the same covered turn")
	}
	next := e.tracker.Begin("再加十万", false)
	e.userSince = time.Now()
	e.lastListenerAudioEnd = e.userSince.Add(-time.Millisecond)
	e.sayOpener(next)
	if next.openerCoveredByListener {
		t.Fatal("listener from previous utterance suppressed a fresh turn")
	}
}

func TestPendingFillerSurvivesRewriteUntilWordsAreKnown(t *testing.T) {
	c := fillerCandidate{ctx: context.Background(), hypothesis: "这个"}
	for _, words := range []string{"", "配个二十万"} {
		if !c.matches(words, true) || c.matches(words, false) {
			t.Fatalf("pending phrase must survive preparation and cannot qualify for release on %q", words)
		}
	}
	c.text = "这个险种"
	if c.matches("配个二十万", false) {
		t.Fatal("specific phrase from the obsolete transcript qualified for playback")
	}
	c.text = "听到了。"
	if !c.matches("配个二十万", false) {
		t.Fatal("neutral phrase did not survive the rewrite")
	}
}
