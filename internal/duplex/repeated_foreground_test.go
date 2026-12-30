package duplex

import (
	"testing"

	"github.com/chuanmingliu/golive/internal/live"
)

func TestInterruptedQualifierAfterASRPause(t *testing.T) {
	for _, tt := range []struct {
		request, tail string
		join          bool
	}{
		{"那车身，被划了，没撞车那种。", "能赔吗？", true},
		{"杯盖,裂了，没有变形那种。", "能用吗？", true},
		{"杯盖裂了，没有变形那种。", "杯底能用吗？", false},
		{"那车身，被划了，没撞车那种。", "另外，能赔吗？", false},
		{"告诉我，车身被划了，没撞车那种。", "能赔吗？", false},
		{"要多久，杯盖裂了，没有变形那种。", "能用吗？", false},
		{"先算。", "算好了，报我总价。", true},
		{"你先算。", "算完了告诉我总保费。", true},
		{"先算。", "算好了，报我总价，再看看其他选项。", false},
		{"先算一下运费。", "算好了，报我总价。", false},
		{"先算。", "解释下总价。", false},
		{"先算。", "改成五百万再报我总价。", false},
	} {
		cp := &live.InterruptionContext{Request: tt.request}
		if got := splitQuestionTail(cp, tt.tail); got != tt.join {
			t.Errorf("%s + %s matched %v, want %v", tt.request, tt.tail, got, tt.join)
		}
		cp.Completed = "说完的一点。"
		if splitQuestionTail(cp, tt.tail) {
			t.Errorf("folded after completed point: %s", tt.request)
		}
	}
}

func TestRepeatedQuestionReplaysFullAnswer(t *testing.T) {
	for _, tc := range []struct {
		body, cut, draft, spoken string
		done                     bool
	}{
		{"先核对车辆信息、", "险种和保费，确认无误后提交投保，再按提示付款。", "", "先核对车辆信息、险种和保费，确认无误后提交投保，再按提示付款。", true},
		{"先核对信息，", "再付款。", "", "先核对信息，再付款。", true},
		{"先核对信息，", "再付款。", "", "先核对信息。", false},
		{"先核对信息，", "再付款。", "最后确认收据。", "先核对信息，再付款。", false},
		{"先核对信息，", "再付款。", "", "先核对信息，再付款", false},
	} {
		o := &speechObligation{checkpoint: live.InterruptionContext{Request: "那后面，怎么购买？", Completed: tc.body, Segment: tc.cut, Draft: tc.draft}}
		q := obligationQueue{stack: []*speechObligation{o}}
		q.settleForeground(tc.spoken)
		if q.pending() == tc.done {
			t.Errorf("spoken %q, outstanding %d, want done %v", tc.spoken, len(q.stack), tc.done)
		}
	}
}
