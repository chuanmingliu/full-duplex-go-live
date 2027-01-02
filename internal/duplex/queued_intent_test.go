package duplex

import (
	"testing"

	"github.com/chuanmingliu/golive/internal/live"
)

func TestQueuedIntentAfterSpeechCorrection(t *testing.T) {
	for _, tc := range []struct {
		utterance string
		cancel    bool
	}{
		{"别说那么快，接着讲。", false},
		{"请别讲得这么慢，继续。", false},
		{"不要说方言，改用普通话。", false},
		{"先别说了，我只想听结论。", true},
		{"之前的不要再讲了。", true},
		{"不用继续了，讲点别的吧。", true},
		{"Forget it", true},
		{"好的，刚才的不用继续讲了。", true},
	} {
		if got := cancelsOutstanding(tc.utterance); got != tc.cancel {
			t.Errorf("cancel %q = %v", tc.utterance, got)
		}
	}
}

func TestQueuedIntentPreservesQuestionBoundaries(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		join bool
	}{
		{"如果材料淋湿了…", "会不会影响强度？", true},
		{"如果材料淋湿了，", "表面， 会不会脱色？", true},
		{"上传文件以后，", "通常多久才能看到结果？", true},
		{"上传文件以后。", "题外话多久下班？", false},
		{"要是台灯摔了。", "对了，明天会下雨吗？", false},
		{"要是台灯摔了。", "能修吗？要多久？", false},
		{"翻译一下毕业之后。", "多久能收到？", false},
		{"这个耳机呢？", "能不能换？", true},
		{"这个耳机呢？", "能不能换？另外运费呢？", false},
	} {
		cp := &live.InterruptionContext{ItemID: "item_1", Request: tc.a}
		if got := splitQuestionTail(cp, tc.b); got != tc.join {
			t.Errorf("join %q + %q = %v", tc.a, tc.b, got)
		}
	}
	if repeatedQuestionKey("这项保费是24.5元吗？") == repeatedQuestionKey("这项保费是245元吗？") {
		t.Fatal("punctuation changed a price")
	}
}

func TestPreserveUnspokenRequestsOnly(t *testing.T) {
	for _, tc := range []struct {
		ask  string
		want bool
	}{
		{"草莓怎么储存。", true}, {"请列出三个清洁步骤。", true}, {"Please list the options.", true},
		{"先帮我算一下价格。", false}, {"我先记一下。", false}, {"已经明白了。", false},
	} {
		opts := quoteConfig()
		opts.Cfg.Duplex.InterruptionRecovery = true
		e := New(opts, Deps{LLM: obligationModel{}})
		turn := e.beginCallerTurn(tc.ask, false)
		e.commitTurn(turn)
		got := e.interruptionSnapshot()
		e.Close()
		if (got != nil) != tc.want {
			t.Errorf("checkpoint for %q: %+v", tc.ask, got)
		}
	}
}
