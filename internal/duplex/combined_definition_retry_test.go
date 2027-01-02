package duplex

import (
	"testing"

	"github.com/chuanmingliu/golive/internal/live"
)

func TestCombinedDefinitionRetry(t *testing.T) {
	e, _, _, _ := newAckHandoffTest(t)
	q := &e.obligations
	for _, req := range []string{"讲讲杯盖", "免赔额是什么意思？"} {
		e.enqueueSpeech(live.InterruptionContext{ItemID: req, Request: req})
	}
	first := e.tracker.Begin("", false)
	q.bindResume(first, q.next())
	raw := `{"1":"免赔额就是这部分损失得由您自己承担。","2":"杯盖能减少蒸发。"}`
	if got := first.combinedText(raw); got != "免赔额就是这部分损失得由您自己承担。杯盖能减少蒸发。" {
		t.Fatal(got)
	}
	e.settleCombined(first, "", true)
	retry := e.tracker.Begin("", false)
	q.bindResume(retry, q.next())
	const want = "免赔额，这部分损失得由您自己承担。杯盖能减少蒸发。"
	if got := retry.combinedText(raw); got != want {
		t.Fatal(got)
	}
	e.settleCombined(retry, want, false)
	if q.pending() {
		t.Fatal("receipt for shortened speech did not settle queue")
	}
}

func TestCombinedDefinitionRetryPreservesPredicate(t *testing.T) {
	const req = "什么是热传导？"
	if got := compactDefinitionRetry(req, "热传导指的是这种热量传递需要直接接触。"); got != "热传导，这种热量传递需要直接接触。" {
		t.Fatal(got)
	}
	for _, part := range []string{"热传导不是这种热量传递需要直接接触。", "热传导就是这种热量传递需要三秒。", "热传导就是这种热量传递需要1秒。", "热传导就是能量转移。", "辐射就是这种热量传递需要直接接触。"} {
		if got := compactDefinitionRetry(req, part); got != part {
			t.Fatalf("%q became %q", part, got)
		}
	}
}
