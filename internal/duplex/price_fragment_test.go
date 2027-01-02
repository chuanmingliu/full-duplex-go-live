package duplex

import (
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/tools"
)

func fragmentedPrice(t *testing.T, queued bool) (*Engine, *tools.Task) {
	t.Helper()
	e, _, task, p := readyQuoteHandoff(t)
	e.opts.Delegation = ""
	e.opts.Cfg.Duplex.InterruptionRecovery = true
	e.opts.Cfg.Duplex.QuoteInterruptionRecovery = true
	e.tools.byName = map[string]tools.Tool{task.Tool.Name: task.Tool}
	e.tools.recent = map[string]recentCall{task.Tool.Name: {id: task.ID, args: "{}", at: time.Now()}}
	p.turn.Transcript = "不是，咱们最低报价。"
	e.tools.origins[task.ID] = taskOriginFromTurn(p.turn)
	e.pendingInterruption = &live.InterruptionContext{ItemID: p.turn.ID, Request: p.turn.Transcript}
	e.speechEndAt = time.Now().Add(-400 * time.Millisecond)
	e.userOpen = true
	e.continueWith(p)
	if queued {
		e.onTaskDone(task)
	}
	e.userOpen = false
	return e, task
}

func TestPriceFragmentSharesOneCallback(t *testing.T) {
	for _, queued := range []bool{false, true} {
		e, task := fragmentedPrice(t, queued)
		first := e.lastCommitted
		e.specTurn = e.beginCallerTurn("多少钱", true)
		e.bindInterruption(e.specTurn)
		if !e.handleExplicitQuote("多少钱？") {
			t.Fatalf("queued=%v: requested another answer for the same price", queued)
		}
		current := e.lastCommitted
		if current == first || !e.recordedUser[current.ID] || !e.recordedUser[first.ID] || !current.Timings().SpeechEndAt.Equal(e.speechEndAt) || e.pendingInterruption != nil || e.specTurn != nil || e.obligations.pending() {
			t.Fatal("lost caller provenance or retained a redundant promise")
		}
		if !queued {
			state := e.tools.coalesced[task.ID]
			if state == nil || len(state.origins) != 1 || state.origins[0].turnID != current.ID {
				t.Fatal("price tail not attributed to the same task")
			}
			e.onTaskDone(task)
		}
		result := e.tracker.Current()
		if e.tools.delivered != 1 || !result.QuoteResult || result.Readout == "" || len(e.continuations) != 0 || e.tools.ackPending[task.ID] {
			t.Fatalf("queued=%v: did not deliver one ready price directly, delivered=%d", queued, e.tools.delivered)
		}
	}
}

func TestPriceFragmentKeepsIndependentRequests(t *testing.T) {
	for _, kind := range []string{"explanation", "coverage", "other task", "memory", "revision", "different owner", "no origin", "expired", "failed", "compound", "different plan", "cancellation", "default plan", "prior price", "full question"} {
		t.Run(kind, func(t *testing.T) {
			e, task := fragmentedPrice(t, true)
			text := "我说多少钱？"
			d := &e.tools.deliveries[0]
			r := e.tools.recent[task.Tool.Name]
			switch kind {
			case "explanation":
				text = "免赔额是什么意思？"
			case "coverage":
				text = "车损险多少钱？"
			case "other task":
				r.id = "t2"
			case "memory":
				r.ver++
			case "revision":
				e.tools.quoteRevisionSerial++
			case "different owner":
				e.pendingInterruption.ItemID = "another"
			case "no origin":
				d.origin = taskOrigin{}
			case "expired":
				d.origin.speechEndAt = time.Now().Add(-time.Minute)
			case "failed":
				task.Result.Output = []byte(`{"status":"error"}`)
			case "compound":
				d.origin.request = "帮我报价，然后解释保额。"
			case "different plan":
				r.args = `{"config":{"车损险":false}}`
			case "full question":
				d.origin.request = "一共多少钱？"
				e.pendingInterruption.Request = d.origin.request
			case "prior price":
				e.tools.quotedSelection = true
			case "default plan":
				text = "默认方案多少钱？"
			case "cancellation":
				text = "多少钱？算了不用了。"
			}
			e.tools.recent[task.Tool.Name] = r
			if e.handleExplicitQuote(text) || e.pendingInterruption == nil || d.coalesced != nil {
				t.Fatalf("unrelated caller request was absorbed: %s", kind)
			}
		})
	}
}
