package duplex

import (
	"context"
	"slices"
	"testing"

	"github.com/chuanmingliu/golive/internal/provider/mock"
	"github.com/chuanmingliu/golive/internal/tools"
)

func TestWarmQuoteReceipts(t *testing.T) {
	for _, mode := range []string{"async", "configured", "overlap", "no quote", "sync", "disabled", "no memory", "no panel", "no speech"} {
		t.Run(mode, func(t *testing.T) {
			Phrases().Reset()
			t.Cleanup(Phrases().Reset)
			cfg := quoteConfig().Cfg
			cfg.Duplex.PhraseCache = true
			cfg.Duplex.QuoteInterruptionRecovery = true
			cfg.ToolsBaseURL = "http://panel.invalid"
			tool := &cfg.Tools[len(cfg.Tools)-1]
			tool.Speech = tools.QuoteSpeechName
			switch mode {
			case "configured":
				tool.Ack = "我来查一下。"
			case "overlap":
				tool.Ack = comparisonReceipt
				tool.ResultOpening = multipleEditReceipt
			case "no quote":
				tool.Name = "another"
			case "sync":
				tool.Async = false
			case "disabled":
				cfg.Duplex.QuoteInterruptionRecovery = false
			case "no memory":
				cfg.ToolsMemory = false
			case "no panel":
				cfg.ToolsBaseURL = ""
			case "no speech":
				tool.Speech = ""
			}
			texts := appendToolPhrases(cfg, nil)
			if mode == "configured" && !slices.Contains(texts, tool.Ack) {
				t.Fatalf("initial acknowledgment missing from %q", texts)
			}
			tts := mock.NewTTS()
			ctx := context.Background()
			if n, err := WarmTexts(ctx, cfg, tts, texts, nil); err != nil || n != len(texts) {
				t.Fatalf("warmed %d/%d segments, err=%v", n, len(texts), err)
			}
			want := mode == "async" || mode == "configured" || mode == "overlap"
			for _, text := range []string{"我在核算这个方案的保费。", "我在分别核算这几档的保费。", "我把刚才确认的几项一起算进去。"} {
				parts := segmentWhole(cfg, text)
				if warm := len(MissingPhrases(cfg, tts, parts)) == 0; warm != want {
					t.Fatalf("prewarmed=%v for %q, want %v", warm, text, want)
				}
				for _, part := range parts {
					if i := slices.Index(texts, part); i >= 0 && slices.Contains(texts[i+1:], part) {
						t.Fatalf("duplicate warm-up of %q in %q", part, texts)
					}
				}
			}
		})
	}
}
