package duplex

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/chuanmingliu/golive/internal/provider/mock"
	"github.com/chuanmingliu/golive/internal/tools"
)

func TestReceiptWarmPriority(t *testing.T) {
	Phrases().Reset()
	t.Cleanup(Phrases().Reset)
	panel := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(panel.Close)
	cfg := quoteConfig().Cfg
	cfg.ToolsBaseURL = panel.URL
	cfg.Greeting = "您好。"
	cfg.Duplex.PhraseCache = true
	cfg.Duplex.QuoteInterruptionRecovery = true
	cfg.Duplex.Opener = true
	cfg.Duplex.OpenerPhrases = []string{"知道了，"}
	cfg.Duplex.OpenerQuestionPhrases = []string{"好的，"}
	tool := &cfg.Tools[len(cfg.Tools)-1]
	tool.Speech = tools.QuoteSpeechName
	tool.Ack = "我来查一下。"
	tool.ResultOpening = "算好了。"
	tts := &countingTTS{inner: mock.NewTTS()}
	if _, err := WarmPhrases(context.Background(), cfg, tts, nil); err != nil {
		t.Fatal(err)
	}
	got := tts.synthesized()
	prefix := []string{cfg.Greeting, tool.Ack, tool.ResultOpening}
	if len(got) < len(prefix) || !slices.Equal(got[:len(prefix)], prefix) {
		t.Fatalf("warm starts with %q, want %q first", got, prefix)
	}
	for _, receipt := range []string{initialPriceReceipt, comparisonReceipt, singleVariantReceipt, multipleEditReceipt, singleEditReceipt} {
		pos := slices.Index(got, receipt)
		if pos < len(prefix) || slices.Contains(got[pos+1:], receipt) {
			t.Fatalf("expected one %q after required speech in %q", receipt, got)
		}
		for _, optional := range []string{"知道了，", "好的，"} {
			if slices.Index(got, optional) <= pos {
				t.Fatalf("expected %q after %q in %q", optional, receipt, got)
			}
		}
	}
}

func TestReceiptCacheLimits(t *testing.T) {
	opts := quoteConfig()
	opts.Cfg.Duplex.PhraseCache = true
	opts.Cfg.Duplex.PhraseCacheLearnChars = 2
	p := &speechPipe{e: &Engine{opts: opts}, turn: &Turn{}}
	for _, receipt := range []string{initialPriceReceipt, singleEditReceipt} {
		p.turn.quotePrompt = receipt
		if !p.remembers(receipt) {
			t.Fatalf("can't use fixed receipt %q", receipt)
		}
		p.turn.quotePrompt = receipt + "金额另列。"
		if p.remembers(receipt) || p.remembers(p.turn.quotePrompt) {
			t.Fatal("only the matching public receipt can bypass the length limit")
		}
		p.turn.quotePrompt = receipt
		p.readout = true
		if p.remembers(receipt) {
			t.Fatal("result segment must stay private")
		}
		p.readout = false
		p.e.opts.Cfg.Duplex.PhraseCache = false
		if p.remembers(receipt) {
			t.Fatal("read from disabled cache")
		}
		p.e.opts.Cfg.Duplex.PhraseCache = true
	}
}
