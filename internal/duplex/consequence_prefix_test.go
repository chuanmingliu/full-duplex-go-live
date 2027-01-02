package duplex

import (
	"testing"

	"github.com/chuanmingliu/golive/internal/live"
)

func TestReportedEventConsequence(t *testing.T) {
	for _, tc := range []struct {
		premise, segment, draft, tail string
		join                          bool
	}{
		{"报了保险。", "嗯明白，", "", "第二年续保，会不会涨？", true},
		{"报了保险。", "嗯明白，", "报过保险了。", "第二年续保，会不会涨？", true},
		{"我喝了咖啡。", "好的，", "", "晚上会不会失眠？", true},
		{"已经上传了文件。", "收到。", "", "原件会不会保留？", true},
		{"报了保险？", "嗯明白，", "", "第二年续保，会不会涨？", false},
		{"请报个价。", "嗯明白，", "", "第二年续保，会不会涨？", false},
		{"帮我把三者改了。", "好的，", "", "明年会不会涨？", false},
		{"我选了三百万。", "好的，", "", "明年会不会涨？", false},
		{"报了总价。", "好的，", "", "明年会不会涨？", false},
		{"报了保险。", "嗯明白，", "还要提交材料。", "第二年续保，会不会涨？", false},
		{"报了保险。", "还需要提交材料，", "", "第二年续保，会不会涨？", false},
		{"报了保险。", "嗯明白？", "", "第二年续保，会不会涨？", false},
		{"报了保险。", "嗯明白，", "", "另外，会不会涨？", false},
		{"报了保险。", "嗯明白，", "", "那保额是什么意思？", false},
		{"报了保险。", "嗯明白，", "", "第二年续保，会不会涨？还要什么？", false},
	} {
		cp := &live.InterruptionContext{Request: tc.premise, Segment: tc.segment, Draft: tc.draft}
		if splitQuestionTail(cp, tc.tail) != tc.join {
			t.Errorf("unexpected join decision for %+v", tc)
		}
		cp.Completed = "已经说完的第一点。"
		if splitQuestionTail(cp, tc.tail) {
			t.Errorf("lost substantive work for %+v", tc)
		}
	}
}

func TestReportedEventSurvivesNextCutWithoutDuplicate(t *testing.T) {
	e, _ := newLateContinuationTest(t)
	e.opts.Cfg.Duplex.InterruptionRecovery = true
	e.tools = comparisonChoiceEngine().tools
	before, version := e.memorySnapshot()
	e.enqueueSpeech(live.InterruptionContext{ItemID: "prior", Request: "解释杯盖的作用。", Segment: "杯盖减少热量流失。"})
	turn := e.tracker.Begin("第二年续保，会不会涨？", false)
	turn.interruption = &live.InterruptionContext{ItemID: "premise", Request: "报了保险。", Segment: "嗯明白，"}
	e.commitTurn(turn)
	if len(e.obligations.stack) != 1 || e.obligations.next().checkpoint.ItemID != "prior" || turn.questionPrefix != "报了保险，" {
		t.Fatalf("incorrect queue depth=%d prefix=%q", len(e.obligations.stack), turn.questionPrefix)
	}
	if after, v := e.memorySnapshot(); string(before) != string(after) || version != v || e.tools.quoteRevision != nil || len(e.tools.tasks) != 0 {
		t.Fatal("reported event changed the plan or started a task")
	}
	turn.AppendResponse("会有一点影响，")
	cp := e.interruptionSnapshot()
	if cp == nil || cp.Request != "报了保险，第二年续保，会不会涨？" {
		t.Fatalf("lost full question after another interruption: %+v", cp)
	}
}
