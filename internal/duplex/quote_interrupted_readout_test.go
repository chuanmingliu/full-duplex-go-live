package duplex

import (
	"strings"
	"testing"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/tools"
)

func TestInterruptedReadoutRequest(t *testing.T) {
	e, cb := freeQuote(t)
	d := cb.quoteDelivery
	ts := e.tools
	ts.byName = map[string]tools.Tool{"quote_total": d.task.Tool}
	ts.quoteTaskID = d.task.ID
	ts.lastResult = d.task
	ts.quoteTaskRevision = ts.quoteRevisionSerial
	e.noteQuotePlayback(cb, PlaybackReport{}, true)
	turn := &Turn{ID: "request", interruption: &live.InterruptionContext{ItemID: cb.ID}}
	for _, s := range []string{"你报吧。", "好，您继续说吧。", "那请直接报总价吧。"} {
		turn.Transcript = s
		got := e.directQuoteReply(turn)
		if !strings.Contains(got, d.total.readout()) || turn.ackOnly || !d.total.pending || d.total.heardBy != "" || d.total.owner != cb.ID {
			t.Fatalf("readout for %q = %q, pending=%v, status=%s", s, got, d.total.pending, d.status)
		}
	}
	for _, s := range []string{"再算一下吧。", "先别报吧。", "你报吧？", "你报吧，免赔额呢？", "你报吧，改三百万。", "继续。", "换个方案直接报吧。"} {
		turn.Transcript = s
		if got := e.interruptedReadout(turn); got != "" {
			t.Errorf("unexpected readout %q for %q", got, s)
		}
	}
	turn.Transcript = "你报吧。"
	turn.interruption.ItemID = "other"
	if got := e.interruptedReadout(turn); got != "" {
		t.Fatal("interruption of another response")
	}
	turn.interruption.ItemID = cb.ID
	ts.quoteRevisionSerial++
	if got := e.interruptedReadout(turn); got != "" {
		t.Fatal("stale revision")
	}
	ts.quoteRevisionSerial--
	e.noteTotalPlayback(d, turn, PlaybackReport{SpokenText: d.total.readout()}, false)
	if d.total.pending || e.interruptedReadout(turn) != "" {
		t.Fatal("price repeated after playback")
	}
}

func TestInterruptedReadoutPaced(t *testing.T) {
	testQuotePlaybackRequest(t, "你报吧。", true)
}

func TestQuoteScriptCacheScope(t *testing.T) {
	e, cb := freeQuote(t)
	d := &e.opts.Cfg.Duplex
	d.PhraseCache = true
	d.PhraseCacheLearnChars = 2
	turn := &Turn{}
	p := &speechPipe{e: e, turn: turn}
	for _, text := range []string{singleVariantReceipt, comparisonReceipt, multipleEditReceipt} {
		turn.quotePrompt = text
		if !p.remembers(text) || p.remembers(text+"其他") {
			t.Fatal("receipt cache scope", text)
		}
		d.PhraseCache = false
		if p.remembers(text) {
			t.Fatal("cache disabled")
		}
		d.PhraseCache = true
		turn.quotePrompt = ""
		if p.remembers(text) {
			t.Fatal("ordinary speech")
		}
	}
	turn.resumedReadout = true
	d.PhraseCacheLearnChars = 100
	if p.remembers(cb.quoteDelivery.total.readout()) {
		t.Fatal("stored customer-specific result")
	}
}
