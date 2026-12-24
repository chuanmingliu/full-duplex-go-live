package duplex

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/tools"
)

type comparisonDispatchExecutor struct{ requests chan tools.Request }

func (q *comparisonDispatchExecutor) Execute(ctx context.Context, _ tools.Tool, req tools.Request) tools.Result {
	q.requests <- req
	if strings.Contains(string(req.Arguments), `"configs"`) {
		return tools.Result{Output: json.RawMessage(`{"status":"quote","compare":true,"total":100,"currency":"CNY","variants":[{"label":"三者险300万","total":110},{"label":"三者险400万","total":120}]}`)}
	}
	<-ctx.Done()
	return tools.Result{Err: ctx.Err()}
}

func TestQuoteComparisonFinalDispatchWithoutProviderTool(t *testing.T) {
	for _, tc := range []struct {
		name, lead, choice, want string
	}{
		{"reversed lead", "三者险想比较一下。", "那就选，三百万这档吧。", "300万"},
		{"uncached tiers", "三者险这两个方案给我比一比。", "我选四百万那档。", "400万"},
		{"combined name", "想对比一下三者险。", "那选三百万那一档，对了，你叫什么名字？", "300万"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := quoteConfig()
			c := newCollector(opts.Cfg.ClientRate)
			q := &comparisonDispatchExecutor{requests: make(chan tools.Request, 4)}
			// This provider can only say its name. It will never issue a tool
			// call, even when ToolChoice requests one.
			e := startQuoteEngine(t, opts, Deps{ASR: newTrailingASR(""), LLM: &oneDeltaLLM{text: "我叫小林。"}, Emit: c.emit}, q)
			e.SeedMemory(map[string]any{"quote": map[string]any{"三者险": "200万", "车损险": true}})
			speech, err := tools.ParseQuoteSpeech([]byte(`{"confirm_revisions":true,"posthook_status":"quote","posthook":"算好了。","compare_template":"三者险300万一共110元，400万一共120元。"}`))
			if err != nil {
				t.Fatal(err)
			}
			next := func() tools.Request {
				t.Helper()
				select {
				case req := <-q.requests:
					return req
				case <-time.After(3 * time.Second):
					t.Fatal("missing pricing request")
					return tools.Request{}
				}
			}
			// Exercise the actual executor, result delivery and final transcript
			// path. The comparison and later rider use normal server submissions.
			submit := func(text, args string) string {
				e.requestedLiability.hear(text, e.liabilityOptions())
				turn := e.tracker.Begin(text, false)
				call := revisionCall(args)
				call.ID = "call_" + turn.ID
				out, _, _ := e.submitTask(backendJob{turn: turn}, call, e.tools.byName[call.Name])
				return out
			}
			stage := make(chan string, 1)
			e.post(func() {
				tool := e.tools.byName["quote_total"]
				tool = tool.WithSpeech(speech)
				e.tools.byName[tool.Name] = tool
				e.tools.quotedSelection = true
				e.tools.quoteBrief = comparisonChoiceEngine().tools.quoteBrief
				out := submit(tc.lead, twoLimitArgs)
				if p := e.tools.quoteRevision; p != nil {
					out = submit("没有其他调整，就按三百万和四百万两档。", confirmationArgs(p.ID, "confirm"))
				}
				stage <- out
			})
			if out := <-stage; !strings.Contains(out, `"running"`) {
				t.Fatal(out)
			}
			if req := next(); !strings.Contains(string(req.Arguments), `"configs"`) {
				t.Fatal(string(req.Arguments))
			}
			// A transcript alone does not produce a VAD onset. Wait for a clean
			// floor before the next simulated utterance.
			played := func(fragment string) bool {
				if !strings.Contains(c.allOutput(), fragment) {
					return false
				}
				available := make(chan bool, 1)
				e.post(func() { available <- !e.assistantHasFloor() })
				return <-available
			}
			waitFor(t, "comparison readout", 5*time.Second, func() bool { return played("120元") })
			if tc.name != "combined name" {
				e.post(func() { e.onFinalTranscript(nil, "请问您怎么称呼？") })
				waitFor(t, "name", 3*time.Second, func() bool { return played("小林") })
			}
			e.post(func() {
				e.onFinalTranscript(nil, tc.choice)
				p := e.tools.quoteRevision
				memory, _ := e.memorySnapshot()
				if p == nil || p.Config["三者险"] != tc.want || len(p.Configs) != 0 || !strings.Contains(string(memory), `"三者险":"200万"`) {
					stage <- revisionReply("missing_choice", string(memory), p)
					return
				}
				stage <- ""
			})
			if out := <-stage; out != "" {
				t.Fatal(out)
			}
			if len(q.requests) != 0 {
				t.Fatal("selection started pricing without confirmation")
			}
			if tc.name == "combined name" {
				waitFor(t, "combined name answer", 3*time.Second, func() bool { return strings.Contains(c.allOutput(), "小林") })
			} else {
				waitFor(t, "staged readback", 3*time.Second, func() bool { return strings.Contains(c.allOutput(), "三者险按"+tc.want) })
			}
			e.post(func() {
				e.onFinalTranscript(nil, "医保。")
				out := submit("医保外用药，我想按共享保额加上。", `{"config":{"医保外用药责任险-三者":"共享保额"}}`)
				p := e.tools.quoteRevision
				if p != nil && p.Config["三者险"] == tc.want && p.Config[thirdPartyMedical] == "共享保额" {
					out = submit("确认报价。", confirmationArgs(p.ID, "confirm"))
				}
				stage <- out
			})
			if out := <-stage; !strings.Contains(out, `"running"`) {
				t.Fatal(out)
			}
			req := next()
			var args struct{ Config map[string]any }
			if json.Unmarshal(req.Arguments, &args) != nil || args.Config["三者险"] != tc.want || args.Config["车损险"] != true || args.Config[thirdPartyMedical] != "共享保额" {
				t.Fatalf("confirmed payload lost selection: %s", req.Arguments)
			}
		})
	}
}

func TestQuoteComparisonFallbackRejectsStaleOrDisplacedContext(t *testing.T) {
	for _, reason := range []string{"different coverage", "new price", "changed inputs", "expired plan", "failed quote", "cancelled revision", "ambiguous", "not confirmed"} {
		t.Run(reason, func(t *testing.T) {
			e := comparisonChoiceEngine()
			last := e.tools.lastResult
			last.ID, e.tools.quoteTaskID, e.tools.confirmedRevision = "comparison", "comparison", "revision"
			last.Request.Arguments = json.RawMessage(twoLimitArgs)
			last.Request.Memory, _ = e.memorySnapshot()
			switch reason {
			case "different coverage":
				e.requestedLiability.hear("司机的医保外呢？", e.liabilityOptions())
			case "new price":
				e.tools.quoteTaskID = "new"
			case "changed inputs":
				e.tools.memory.Patch([]byte(`{"quote":{"车损险":false}}`))
			case "expired plan":
				last.Request.QuotePlanVersion++
			case "failed quote":
				last.Result.Output = json.RawMessage(`{"status":"error"}`)
			case "cancelled revision":
				e.tools.quoteRevisionSerial++
			case "ambiguous":
				last.Request.Arguments = json.RawMessage(`{"configs":[{"三者险":"300万"},{"三者险":"300万","车损险":false}]}`)
			case "not confirmed":
				e.tools.confirmedRevision = ""
			}
			if choice, _ := e.comparedLiabilityOption("我选三百万。"); choice != nil {
				t.Fatalf("selected %v", choice)
			}
		})
	}
}
