package duplex

import (
	"github.com/chuanmingliu/golive/internal/live"
	"testing"
)

func TestSplitLimitUsesCurrentQuote(t *testing.T) {
	e, task, turn := g39QuoteInFlight(t)
	turn.Transcript = "保额。"
	cp := &live.InterruptionContext{ItemID: "prior", Request: "那，车损险这块。", Segment: "您想怎么调？"}
	turn.interruption = cp
	if got := e.splitLimitReply(turn); got != "" {
		t.Fatalf("borrowed prior price while computing %q", got)
	}
	task.Result.Output = []byte(g39QuoteData)
	e.onTaskDone(task)
	for _, tc := range []struct{ topic, tail, want string }{
		{"那，车损险这块。", "保额。", "车损险的保额是83万。"},
		{"三者险这块儿。", "额度。", "三者险的保额是200万。"},
		{"车损险这块。", "免赔额。", ""},
		{"车损险这块。", "保额是什么意思？", ""},
		{"车损险这块。", "改保额。", ""},
		{"车损险，三者险这块。", "保额。", ""},
		{"乘客险这块。", "保额。", ""},
		{"讲讲车损险这块。", "额度。", ""},
	} {
		cp.Request, turn.Transcript = tc.topic, tc.tail
		if got := e.splitLimitReply(turn); got != tc.want {
			t.Errorf("%s %s got %q want %q", tc.topic, tc.tail, got, tc.want)
		}
	}
	cp.Request, turn.Transcript, cp.Completed = "那，车损险这块。", "保额。", "另一件事。"
	if s := e.splitLimitReply(turn); s != "" {
		t.Fatalf("overrode a completed subject: %s", s)
	}
}
