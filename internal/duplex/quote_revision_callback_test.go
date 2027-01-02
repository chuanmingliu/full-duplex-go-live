package duplex

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider/mock"
	"github.com/chuanmingliu/golive/internal/tools"
)

const revisedCallbackOutput = `{"status":"quote","currency":"CNY","total":11088.2,"selection":{"车损险":true,"三者险":"300万"},"lines":[{"coverage":"车损险","choice":"投保","premium":7560},{"coverage":"三者险","choice":"300万","premium":3528.2}]}`

type revisionCallbackExecutor struct{}

func (revisionCallbackExecutor) Execute(context.Context, tools.Tool, tools.Request) tools.Result {
	return tools.Result{Output: []byte(revisedCallbackOutput)}
}

// Drive submission, deferred delivery and the player on one test thread. The
// completion is posted by a real worker while another caller answer is active.
func TestDelayedRevisionClosesAfterIndependentAnswer(t *testing.T) {
	for _, tc := range []struct{ name, direction, prefix string }{
		{"price", "", ""},
		{"requested_scope", "再说方案的保障范围，最后报总价。", "这份方案包括车损险、三者险300万。"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testConfig()
			cfg.Duplex.QuoteInterruptionRecovery = true
			cfg.Duplex.PlaybackPaced = false
			cfg.Duplex.PhraseCache = false
			c := newCollector(cfg.ClientRate)
			e := New(Options{Cfg: cfg, Delegation: live.DelegationClient, ClientDelegation: "manual"}, Deps{TTS: mock.NewTTS(), Emit: c.emit})
			e.ctx = context.Background()
			t.Cleanup(e.Close)
			ts := confirmationEngine().tools
			e.tools = ts
			ts.tasks = make(map[string]*tools.Task)
			ts.latest = make(map[string]string)
			ts.pool = tools.NewPool(revisionCallbackExecutor{}, 1)
			_, response := e.prepareQuoteRevision(&Turn{ID: "edit", Transcript: "三者改成三百万。"}, revisionCall(`{"config":{"三者险":"300万"}}`))
			if ts.quoteRevision == nil {
				t.Fatal(response)
			}
			confirmed := e.tracker.Begin("没有了。", false)
			confirmed.MarkSpeechEnd(time.Now(), 1200, 380)
			e.commitTurn(confirmed)
			call := revisionCall(confirmationArgs(ts.quoteRevision.ID, "confirm"))
			reply, _, _ := e.submitTask(backendJob{turn: confirmed}, call, ts.byName["quote_total"])
			if !strings.Contains(reply, `"running"`) {
				t.Fatal(reply)
			}
			confirmed.markCompletedNaturally()
			if tc.direction != "" {
				e.rememberQuoteScope(&Turn{Transcript: tc.direction})
			}
			question := e.tracker.Begin("那车损险保额是？固定的吗？", false)
			question.MarkSpeechEnd(time.Now(), 1200, 380)
			e.commitTurn(question)
			e.ensureUserRecorded(question)
			e.backendPending.Store(1)
			waitFor(t, "result to yield to independent answer", time.Second, func() bool {
				e.runPosted()
				return len(ts.deliveries) == 1 && ts.deliveries[0].protectedCaller == question.ID
			})
			if ts.delivered != 0 || e.tracker.Current() != question {
				t.Fatal("result cut the independent answer")
			}
			question.AppendResponse("车损险保额按车辆实际价值确定。")
			question.markCompletedNaturally()
			e.backendPending.Store(0)
			e.maybeDeliver()
			callback := e.tracker.Current()
			want := tc.prefix + "这份方案的总保费是11088.2元。"
			if !callback.Scripted || callback.Readout != want || callback.quoteDelivery == nil {
				t.Fatalf("missing current plan readout: scripted=%v readout=%q", callback.Scripted, callback.Readout)
			}
			awaitHandoffSignal(t, e.speech.Load().done)
			if len(e.player.queue) == 0 || e.player.queue[len(e.player.queue)-1].Kind != SegEnd {
				t.Fatal("speech did not finish queuing")
			}
			d := callback.quoteDelivery
			if !d.total.pending || d.total.heardBy != "" {
				t.Fatal("queued speech is not a playback receipt")
			}
			e.player.OnTurnDone(func(r PlaybackReport) {
				e.noteQuotePlayback(callback, r, false)
				e.player.Close()
			})
			e.player.Run(&e.gen)
			e.maybeDeliver()
			if got := c.allOutput(); got != want || d.total.heardBy != callback.ID || d.total.pending || d.status != "complete" || ts.delivered != 1 {
				t.Fatalf("output=%q receipt=%+v status=%q callbacks=%d", got, d.total, d.status, ts.delivered)
			}
			if tc.prefix != "" {
				// A late cut after the coverage must reopen just the amount.
				e.noteQuotePlayback(callback, PlaybackReport{SpokenText: want, completedText: tc.prefix}, true)
				if !d.total.pending || d.coverageRemaining() != 0 || d.status != "interrupted" {
					t.Fatalf("late cut lost remaining total or repeated coverage: %+v", d)
				}
			}
		})
	}
}

func TestDelayedRevisionScopeGuards(t *testing.T) {
	for _, name := range []string{"immediate", "unconfirmed", "other_task", "draft", "unresolved", "plan_changed", "configured", "empty_coverage", "comparison", "variants", "skipped", "foreign", "no_currency", "precomputed", "missing_total", "recovery_off"} {
		t.Run(name, func(t *testing.T) {
			e, first := freeQuote(t)
			task := first.quoteDelivery.task
			task.Result.Output = []byte(revisedCallbackOutput)
			task.Request.QuotePlanVersion = e.quotePlanVersion("quote_total")
			delivery := taskDelivery{task: task, protectedCaller: "later"}
			cb := &Turn{ID: "revision", QuoteResult: true}
			ts := e.tools
			ts.quoteTaskID, ts.quoteTaskSingleRevision = task.ID, true
			switch name {
			case "immediate":
				delivery.protectedCaller = ""
			case "unconfirmed":
				ts.quoteTaskSingleRevision = false
			case "other_task":
				ts.quoteTaskID = "newer"
			case "draft":
				ts.quoteRevision = &pendingQuoteRevision{}
			case "unresolved":
				ts.unresolvedQuoteRequests = []unresolvedQuoteRequest{{}}
			case "plan_changed":
				task.Request.QuotePlanVersion++
			case "configured":
				cb.Readout = "按配置播报。"
			case "empty_coverage":
				cb.originRequest = "说说方案的保障范围。"
				task.Result.Output = []byte(`{"status":"quote","currency":"CNY","total":100}`)
			case "comparison":
				task.Request.Arguments = []byte(`{"configs":[{"三者险":"300万"}]}`)
			case "variants":
				task.Result.Output = []byte(`{"status":"quote","currency":"CNY","total":100,"variants":[{"total":105}]}`)
			case "skipped":
				task.Result.Output = []byte(`{"status":"quote","currency":"CNY","total":100,"skipped":["车损险"]}`)
			case "foreign":
				task.Result.Output = []byte(`{"status":"quote","currency":"USD","total":100}`)
			case "no_currency":
				task.Result.Output = []byte(`{"status":"quote","total":100}`)
			case "precomputed":
				task.Result.Output = []byte(`{"status":"quote","currency":"CNY","total":100,"default":true}`)
			case "missing_total":
				task.Result.Output = []byte(`{"status":"quote","currency":"CNY"}`)
			case "recovery_off":
				e.opts.Cfg.Duplex.QuoteInterruptionRecovery = false
			}
			e.startQuoteDelivery(task, cb)
			if e.playDelayedRevision(cb, delivery) || cb.Scripted {
				t.Fatal("unsafe scripted callback")
			}
		})
	}
}
