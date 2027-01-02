package duplex

import (
	"testing"

	"github.com/chuanmingliu/golive/internal/live"
)

func TestDetachedShortPredicate(t *testing.T) {
	cp := &live.InterruptionContext{ItemID: "topic", Request: "那剐蹭呢？", Segment: "剐蹭"}
	for _, text := range []string{"也算", "也算吗", "也能赔吗"} {
		if !splitQuestionTail(cp, text) {
			t.Errorf("lost predicate %q", text)
		}
	}
	for _, text := range []string{"也算一下保费", "也算三百万", "另外呢", "也算吗那保费呢", "也要报个价"} {
		if splitQuestionTail(cp, text) {
			t.Errorf("lost independent %q", text)
		}
	}
	cp.Completed = "剐蹭属于车损。"
	if splitQuestionTail(cp, "也算") {
		t.Fatal("already heard a full clause")
	}
}
