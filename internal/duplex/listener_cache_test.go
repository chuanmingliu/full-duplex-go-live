package duplex

import (
	"context"
	"errors"
	"testing"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/chuanmingliu/golive/internal/provider/mock"
	"github.com/chuanmingliu/golive/internal/tools"
)

type unavailableListenerVoice struct{ *mock.TTS }

func (unavailableListenerVoice) Open(context.Context, provider.TTSOptions) (provider.TTSStream, error) {
	return nil, errors.New("unavailable")
}
func TestListenerUsesCachedAudioWithUnavailableTTS(t *testing.T) {
	for _, tc := range []struct{ text, played, stage string }{{"明白。", "明白。", "audio_cache_hit"}, {"您继续。", "嗯嗯", "audio_fallback"}} {
		cfg := testConfig()
		cfg.Duplex.PhraseCache = true
		rec := newCollector(cfg.ClientRate)
		main := mock.NewTTS()
		e := New(Options{Cfg: cfg, Voice: "listener-cache-test", ClientRate: cfg.ClientRate}, Deps{LLM: &listenerFixtureLLM{reply: tc.text}, TTS: main, ListenerTTS: unavailableListenerVoice{main}, Emit: rec.emit})
		e.ctx, e.cancel = context.WithCancel(context.Background())
		e.listenerConfig = tools.BackchannelService{Enabled: true, Prompt: "倾听"}
		e.userOpen = true
		e.asrRun = &asrRun{lastText: "我在市区开车"}
		Phrases().Put(e.phraseKey(NormalizePhrase(tc.played)), PhraseAudio{PCM: voiced(cfg.ClientRate, 200, .3), Rate: cfg.ClientRate})
		e.prepareListener()
		e.wg.Wait()
		e.runPosted()
		if e.listener == nil || !e.listener.ready || e.listener.text != tc.played || main.Opens() != 0 {
			t.Fatal(tc, e.listener)
		}
		if rec.find(func(v any) bool { x, ok := v.(live.BackchannelStageEvent); return ok && x.Stage == tc.stage }) == nil {
			t.Fatal("missing source", tc)
		}
		e.stopListener("test")
		e.cancel()
	}
}
