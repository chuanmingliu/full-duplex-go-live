package duplex

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/tools"
)

// The provider only promises a calculation. An explicit new total during
// the matching readback must actually dispatch, including after ASR revision.
func TestExplicitTotalDuringStagedReadback(t *testing.T) {
	for _, text := range []string{"重新报个总价。", "然后，重新报个总价。"} {
		t.Run(text, func(t *testing.T) {
			opts := quoteConfig()
			opts.Cfg.Duplex.InterruptionRecovery = true
			opts.Cfg.Duplex.QuoteInterruptionRecovery = true
			c := newCollector(opts.Cfg.ClientRate)
			q := &blockedRevisionQuote{requests: make(chan tools.Request, 3)}
			e := startQuoteEngine(t, opts, Deps{ASR: newTrailingASR(""), LLM: &oneDeltaLLM{text: "这就给您算。"}, Emit: c.emit}, q)
			e.SeedMemory(map[string]any{"quote": map[string]any{"三者险": "200万", "车损险": true}})
			e.post(func() {
				setUpRiderBase(e)
				e.onFinalTranscript(nil, "三项都按共享保额加上。")
			})
			waitFor(t, "started staged readback", 3*time.Second, func() bool {
				return c.audioMS() > 0 && strings.Contains(c.allOutput(), "共享保额")
			})
			result := make(chan string, 1)
			e.post(func() {
				rev := e.tools.quoteRevision
				e.captureInterruption()
				e.interrupt()
				if rev == nil || rev.readback == nil || e.pendingInterruption == nil {
					result <- "missing staged readback or cut"
					return
				}
				e.startSpeculativeTurn("重新报个总价。")
				if len(e.tools.tasks) != 0 || e.tools.confirmedRevision != "" {
					result <- "confirmed on interim text"
					return
				}
				e.speechEndAt = time.Now()
				e.onFinalTranscript(nil, text)
				if e.tools.confirmedRevision != rev.ID || e.tools.quoteRevision != nil || e.tools.async != 1 || e.obligations.pending() {
					result <- "missing submission or stale readback"
					return
				}
				result <- ""
			})
			if err := <-result; err != "" {
				t.Fatal(err)
			}
			req := revisionRequest(t, q)
			var args struct{ Config map[string]any }
			if json.Unmarshal(req.Arguments, &args) != nil || len(args.Config) != 5 || args.Config["三者险"] != "200万" || args.Config["车损险"] != true {
				t.Fatal("changed the existing selection", string(req.Arguments))
			}
			for _, key := range []string{thirdPartyMedical, driverMedical, passengerMedical} {
				if args.Config[key] != "共享保额" {
					t.Fatalf("lost %s", key)
				}
			}
			waitFor(t, "submitted acknowledgement", 3*time.Second, func() bool {
				return strings.Contains(c.allOutput(), multipleEditReceipt) || strings.Contains(c.allOutput(), "这就给您算")
			})
			if strings.Contains(c.allOutput(), "这就给您算") || len(q.requests) != 0 {
				t.Fatal("played the speculative promise or duplicated the task", c.allOutput())
			}
		})
	}
}

func TestInterruptedRepriceRequiresCurrentExplicitScope(t *testing.T) {
	const text = "请帮我重新算一下总保费。"
	for _, mode := range []string{"named edit", "question", "compound", "negated", "ack", "trailing edit", "missing receipt",
		"wrong owner", "changed selection", "new caller", "unresolved", "old plan", "old memory", "unplayed", "other content", "comparison",
		"unselected scope", "tentative change", "recovery off", "draft waiting", "separate open answer"} {
		t.Run(mode, func(t *testing.T) {
			e := comparisonChoiceEngine()
			e.deps.LLM = &oneDeltaLLM{}
			e.opts.Cfg.Duplex.InterruptionRecovery = true
			e.opts.Cfg.Duplex.QuoteInterruptionRecovery = true
			const edit = "三者险改成四百万。"
			p := stagePromptTest(t, e, edit, `{"config":{"三者险":"400万"}}`)
			p.server = true
			e.lastCommitted = p.turn
			rev := e.tools.quoteRevision
			readback := &Turn{ID: "readback", quotePrompt: e.quotePromptReply(p), originRequest: edit, continuationOrigin: taskOrigin{turnID: p.turn.ID}}
			e.bindStageReadback(p, readback)
			if rev.readback == nil {
				t.Fatal("missing stage readback")
			}
			cp := &live.InterruptionContext{ItemID: readback.ID, Request: edit, Segment: readback.quotePrompt}
			e.pendingInterruption = cp
			request := text
			switch mode {
			case "question":
				request = "重新报个总价？"
			case "compound":
				request = "重新报个总价，保额是什么意思？"
			case "negated":
				request = "不要重新报个总价。"
			case "ack":
				request = "好的。"
			case "trailing edit":
				request = "重新报个总价，三者险改成三百万。"
			case "missing receipt":
				rev.readback = nil
			case "wrong owner":
				cp.Revision++
			case "changed selection":
				rev.Selection["三者险"] = "300万"
			case "new caller":
				e.lastCommitted = &Turn{ID: "other", Transcript: "再等等。"}
			case "unresolved":
				e.tools.unresolvedQuoteRequests = []unresolvedQuoteRequest{{ID: "earlier"}}
			case "old plan":
				e.tools.quoteBrief.Version++
			case "old memory":
				e.tools.memory.Patch([]byte(`{"vehicle":{"value":70000}}`))
			case "unplayed":
				cp.Draft, cp.Segment = cp.Segment, ""
			case "other content":
				cp.Draft = "还有独立的问题。"
			case "comparison":
				rev.Configs = []map[string]any{{"三者险": "200万"}}
			case "unselected scope":
				rev.NeedsMedical = true
			case "tentative change":
				cp.Request = "三者险如果换成四百万。"
				rev.readback.request = cp.Request
				e.lastCommitted.Transcript = cp.Request
			case "recovery off":
				e.opts.Cfg.Duplex.InterruptionRecovery = false
			case "draft waiting":
				e.waitingAnswer = &toolWaitingAnswer{}
			case "separate open answer":
				e.enqueueSpeech(live.InterruptionContext{ItemID: "prior", Request: "解释保额。"})
			}
			want := ""
			if mode == "named edit" || mode == "separate open answer" {
				want = rev.ID
			}
			if got := e.interruptedRepriceID(request); got != want {
				t.Fatalf("got %q, expected %q", got, want)
			}
			if e.tools.quoteRevision != rev || e.tools.confirmedRevision != "" || e.tools.async != 0 || e.obligations.pending() != (mode == "separate open answer") {
				t.Fatal("classification changed state")
			}
		})
	}
}
