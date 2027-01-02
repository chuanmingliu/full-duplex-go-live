package duplex

import (
	"strings"
	"testing"
)

func TestQuoteCoverageGroupedReceipt(t *testing.T) {
	const limit = "三者险300万，"
	const group = "加上三项医保外用药共享保额。"
	const echo = "三项医保外用药都按共享保额算好了，"
	const total = "整单总价11088.2元。"
	for _, tc := range []struct {
		name, completed, reply, missing string
		pending                         bool
	}{
		{"played across two turns", limit, echo + total, "", false},
		{"heard estimate alone", "", echo + total, limit, false},
		{"price alone", limit, total, group, false},
		{"no price", limit, echo, "", true},
		{"wrong count", limit, "两项医保外用药都按共享保额算好了，" + total, group, false},
		{"wrong coverage", limit, "三项座位险都按共享保额算好了，" + total, group, false},
		{"wrong choice", limit, "三项医保外用药都按十万算好了，" + total, group, false},
		{"negated", limit, "不是三项医保外用药都按共享保额算好了，" + total, group, false},
		{"question", limit, "三项医保外用药都按共享保额算好了吗？" + total, group, false},
		{"hypothetical", limit, "如果三项医保外用药都按共享保额算好了，" + total, group, false},
		{"unfinished amount", limit, "三项医保外用药都按共享保" + total, group, false},
		{"late cut", limit, echo + total, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, orig := freeQuote(t)
			task := orig.quoteDelivery.task
			task.Result.Output = []byte(`{"status":"quote","total":11088.2,"lines":[{"coverage":"三者险","choice":"300万"},{"coverage":"医保外用药责任险-三者","choice":"共享保额"},{"coverage":"医保外用药责任险-司机","choice":"共享保额"},{"coverage":"医保外用药责任险-乘客","choice":"共享保额"}]}`)
			cb := &Turn{ID: "callback", QuoteResult: true, originRequest: "然后重新报个总价。", streamingDraft: limit + strings.TrimSuffix(group, "。") + "，总价11088.2元。"}
			e.startQuoteDelivery(task, cb)
			d := cb.quoteDelivery
			e.noteQuotePlayback(cb, PlaybackReport{SpokenText: limit + "加上", completedText: tc.completed}, true)
			inline := &Turn{ID: "inline", Transcript: "你报吧。"}
			e.quoteRecoveryPrompt(inline)
			e.noteQuotePlayback(inline, PlaybackReport{SpokenText: tc.reply}, false)
			if got := strings.Join(d.unheardCoverage(), ""); got != tc.missing || d.total.pending != tc.pending || (d.status == "complete") != (tc.missing == "" && !tc.pending) {
				t.Fatalf("remaining %q, price pending %v, status %q", got, d.total.pending, d.status)
			}
			if tc.name == "late cut" {
				e.noteQuotePlayback(inline, PlaybackReport{SpokenText: echo + "整单", completedText: echo}, true)
				if !d.total.pending || d.coverageRemaining() != 0 {
					t.Fatalf("lost completed coverage %+v", d.coverage)
				}
				e.noteQuotePlayback(inline, PlaybackReport{SpokenText: echo}, true)
				if got := strings.Join(d.unheardCoverage(), ""); got != group || !d.total.pending {
					t.Fatalf("wrong retry %q", got)
				}
			}
		})
	}
}

func TestQuoteCoverageGroupedReceiptStrictBoundaries(t *testing.T) {
	points := coverageReplayPoints("车损险70万，加上两项附加险共享保额")
	if len(points) != 2 || !selectionPlayed(points[1].selectionKey, "两项附加险都按共享保额。") {
		t.Fatal(points)
	}
	for _, text := range []string{"车损险70万元。", "车损险70万吗？", "如果车损险70万，", "不是车损险70万。", "不包含车损险70万。", "车损险70万保费。", "车损险70万5千。", "车损险70"} {
		if selectionPlayed(points[0].selectionKey, text) {
			t.Fatalf("limit incorrectly matched %q", text)
		}
	}
	for _, text := range []string{"车损险70万，加上两项附加险共享保额是共用主险额度", "车损险70万，加上两项附加险共享保额200元", "车损险70万，加上附加险共享保额", "如果车损险70万，加上两项附加险共享保额", "车损险70万，加上两项附加险共享保额，另外还有免赔额"} {
		if got := coverageReplayPoints(text); len(got) != 1 || got[0].selectionKey != "" {
			t.Fatalf("split a dependent clause: %q", text)
		}
	}
}
