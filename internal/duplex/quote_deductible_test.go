package duplex

import (
	"strings"
	"testing"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/tools"
)

func TestDeductibleDefinitionDuringInterruptedQuote(t *testing.T) {
	e, cb := freeQuote(t)
	d := cb.quoteDelivery
	e.tools.byName = map[string]tools.Tool{d.task.Tool.Name: d.task.Tool}
	cb.streamingDraft = "这份报价的总保费是4543元。"
	e.noteQuotePlayback(cb, PlaybackReport{}, true)
	for _, spoken := range []string{
		"免赔额是什么意思？",
		"哎，我问你一下子，你那个免费额是什么意思啊？",
		"那，免费额是啥意思呀？",
		"请问什么是免赔额？",
		"保单里的免赔额是什么意思？",
	} {
		q := &Turn{Transcript: spoken, interruption: &live.InterruptionContext{ItemID: cb.ID}}
		got := e.directQuoteReply(q)
		if !strings.HasPrefix(got, "免赔额") || !strings.Contains(got, "自己承担") || !strings.Contains(got, "金额") || strings.ContainsAny(got, "率%元") {
			t.Errorf("%q got %q, want a deductible amount explanation without a policy claim", spoken, got)
		}
		if q.Transcript != spoken || !d.total.pending || d.status != "interrupted" {
			t.Fatal("answer changed the original transcript or consumed pending quote")
		}
	}
}

func TestDeductibleStandaloneScope(t *testing.T) {
	e, _, _, q := coalescedQuote(t)
	q.Transcript = "免费额是什么意思？"
	if got := e.directQuoteReply(q); got == "" {
		t.Error("missed definition during pending quote")
	}
	for _, text := range []string{
		"免赔率是什么意思？", "绝对免赔率是什么意思？", "免赔额和免赔率有什么区别？",
		"免赔额是多少？", "这份保单有免赔额吗？", "把免赔额去掉", "免赔额是什么意思，三者改成四百万。",
		"帮我报价，再说免赔额是什么意思", "免赔额是什么意思，说完接着报价。", "免费额度是什么意思？",
		"停车免费额是什么意思？", "免赔额呢？",
	} {
		q.Transcript = text
		if got := e.directQuoteReply(q); got != "" {
			t.Errorf("intercepted %q as %q", text, got)
		}
	}
	q.Transcript = "免赔额是什么意思？"
	q.interruption = &live.InterruptionContext{ItemID: "non-quote", Request: "解释下这个现象"}
	if got := e.directQuoteReply(q); got != "" {
		t.Error("discarded unrelated inline continuation")
	}
	q.interruption = nil
	if got := (&Engine{}).directQuoteReply(q); got != "" {
		t.Error("answered outside insurance conversation")
	}
}

func TestDeductibleEarlyQuoteBargeIn(t *testing.T) {
	e, cb := freeQuote(t)
	d := cb.quoteDelivery
	e.tools.byName = map[string]tools.Tool{d.task.Tool.Name: d.task.Tool}
	// The early hypothesis can beat the playback cut to the engine loop.
	q := &Turn{Transcript: "免费额是什么意思？", interruption: &live.InterruptionContext{ItemID: cb.ID}}
	if d.status != "pending" || e.directQuoteReply(q) == "" {
		t.Fatal("missed the in-flight quote before the cut receipt")
	}
	q.interruption = nil
	q.questionPrefix = "给我报个价，顺便问下"
	if got := e.directQuoteReply(q); got != "" {
		t.Fatal("answered only the end of a split request")
	}
	q.questionPrefix = ""
	e.tools.quoteDelivery = nil
	if got := e.directQuoteReply(q); got != "" {
		t.Fatal("interpreted the ASR homophone without an active quotation")
	}
}
