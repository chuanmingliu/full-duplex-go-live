package duplex

import "testing"

func TestPendingPricePermission(t *testing.T) {
	for _, ready := range []bool{false, true} {
		e, task, turn := repeatedPlan(t)
		e.opts.Cfg.Duplex.QuoteInterruptionRecovery = true
		e.tools.quoteTaskSingleRevision = true
		e.tools.confirmedRevision = "r1"
		if ready {
			e.onTaskDone(task)
		}
		for _, text := range []string{"你报吧，免赔额是什么意思？", "好，你报吧？", "不要报吧。", "继续说吧。", "你报吧，改为四百万。"} {
			if e.awaitingPricePermission(text) {
				t.Errorf("consumed %q", text)
			}
		}
		turn.Transcript = "好，你报吧。"
		want := "报价还在核算。"
		if ready {
			want = "报价结果到了。"
		}
		if id := e.quoteWaitTask(turn.Transcript); id != task.ID {
			t.Fatalf("ready %v wait task %q", ready, id)
		}
		if result := e.directQuoteReply(turn); result != want || !turn.ackOnly {
			t.Fatalf("ready %v: %s", ready, result)
		}
		e.tools.quoteRevisionSerial++
		if e.awaitingPricePermission(turn.Transcript) {
			t.Fatal("accepted obsolete task")
		}
	}
}
