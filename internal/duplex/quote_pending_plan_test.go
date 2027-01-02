package duplex

import (
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/live"
)

func TestRepeatedTotalBindsOnlyTheNamedPlan(t *testing.T) {
	const saved = "那默认方案，总共多少钱？"
	const changed = "改完总价多少？"
	for _, queued := range []bool{false, true} {
		e, task, _ := repeatedPlan(t)
		e.tools.lastResult = nil
		if queued {
			e.onTaskDone(task)
		}
		for _, tc := range []struct {
			text, args, mem string
			want            bool
		}{
			{saved, "{}", "{}", true},
			{"默认方案总保费是多少？", "{}", "{}", true},
			{"多少钱？", "{}", "{}", false},
			{saved, "{}", `{"quote":{"三者险":"300万"}}`, false},
			{saved, `{"config":{"三者险":"300万"}}`, "{}", false},
			{saved, `{"configs":[{"三者险":"400万"}]}`, "{}", false},
			{"默认方案总价多少？再加上车损险。", "{}", "{}", false},
			{changed, `{"config":{"三者险":"300万"}}`, "{}", true},
			{"改完总价多少？还有保额呢？", `{"config":{"三者险":"300万"}}`, "{}", false},
			{changed, "{}", "{}", false},
			{changed, `{"configs":[{"三者险":"300万"}]}`, "{}", false},
		} {
			task.Request.Arguments = []byte(tc.args)
			task.Request.Memory = []byte(tc.mem)
			if got := e.repeatedTotalTask(tc.text); (got == task.ID) != tc.want {
				t.Errorf("queued=%v %q args=%q memory=%q: got %q", queued, tc.text, tc.args, tc.mem, got)
			}
		}
	}
}

func TestReadyDefaultPriceOwnsRepeatedQuestion(t *testing.T) {
	e, task, _ := confirmedComparison(t)
	task.Request.Arguments = []byte("{}")
	task.Request.Memory = []byte("{}")
	e.tools.lastResult = nil
	e.tools.origins[task.ID] = taskOrigin{turnID: "first", request: "按默认方案报个价。", speechEndAt: time.Now().Add(-8 * time.Second)}
	task.Result.Output = []byte(`{"status":"quote","currency":"CNY","total":10316,"lines":[]}`)
	e.userOpen = true
	e.onTaskDone(task)
	e.userOpen = false
	const q = "那默认方案，总共多少钱？"
	e.pendingInterruption = &live.InterruptionContext{ItemID: "unrelated", Request: "合同的期限呢？"}
	if e.handleExplicitQuote(q) {
		t.Fatal("displaced an independent explanation")
	}
	e.pendingInterruption = nil
	if !e.handleExplicitQuote(q) || e.tools.delivered != 1 || len(e.tools.deliveries) > 0 || !e.tracker.Current().QuoteResult || e.tools.lastResult != task {
		t.Fatal("ready total should answer the follow-up once without a wait")
	}
}
