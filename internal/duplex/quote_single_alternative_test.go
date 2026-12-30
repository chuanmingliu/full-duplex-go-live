package duplex

import (
	"strings"
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/chuanmingliu/golive/internal/tools"
)

const singleAlternativeChoice = "那就选四百万的吧。"

func hearSingleAlternative(e *Engine) {
	for _, s := range []string{"三者险如果改成两百万。", "那四百万的也帮我算一下，其他都不变。", "没有其他要改的。", singleAlternativeChoice} {
		e.requestedLiability.hear(s, e.liabilityOptions())
	}
}

func TestSingleAlternativeChoiceFinal(t *testing.T) {
	opts := quoteConfig()
	opts.Cfg.Duplex.QuoteInterruptionRecovery = true
	c := newCollector(opts.Cfg.ClientRate)
	q := &comparisonDispatchExecutor{requests: make(chan tools.Request, 2)}
	e := startQuoteEngine(t, opts, Deps{ASR: newTrailingASR(""), LLM: &oneDeltaLLM{text: "不应调用"}, Emit: c.emit}, q)
	e.SeedMemory(map[string]any{"quote": map[string]any{"三者险": "200万", "车损险": true}})
	result := make(chan string, 1)
	e.post(func() {
		ts := e.tools
		src := quotedTierEngine().tools
		tool := ts.byName["quote_total"]
		tool.Speech = &tools.QuoteSpeech{ConfirmRevisions: true}
		ts.byName[tool.Name] = tool
		ts.quoteBrief, ts.quotedSelection = src.quoteBrief, true
		ts.lastResult, ts.lastResultComplete, ts.quoteDelivery = src.lastResult, true, src.quoteDelivery
		ts.lastResult.Tool = tool
		ts.lastResult.Request.Memory, ts.lastResult.Request.MemoryVersion = e.memorySnapshot()
		ts.lastResult.Request.QuotePlanVersion = e.quotePlanVersion("quote_total")
		ts.confirmedRevision, ts.quoteTaskID = src.confirmedRevision, src.quoteTaskID
		ts.quoteRevisionSerial, ts.quoteTaskRevision = src.quoteRevisionSerial, src.quoteTaskRevision
		hearSingleAlternative(e)
		before, v := e.memorySnapshot()
		e.onFinalTranscript(nil, singleAlternativeChoice)
		after, w := e.memorySnapshot()
		p := ts.quoteRevision
		if p == nil || p.Config["三者险"] != "400万" || p.Selection["三者险"] != "400万" || p.Selection["车损险"] != true || len(p.Configs) != 0 ||
			v != w || string(before) != string(after) || ts.confirmedRevision != src.confirmedRevision || ts.async != 0 || len(ts.tasks) != 0 {
			result <- revisionReply("incorrect_stage", string(after), p)
			return
		}
		result <- ""
	})
	if out := <-result; out != "" {
		t.Fatal(out)
	}
	waitFor(t, "chosen tier readback", 3*time.Second, func() bool {
		return strings.Contains(c.allOutput(), "三者险按400万") || strings.Contains(c.allOutput(), "不应调用")
	})
	if got := c.allOutput(); strings.Contains(got, "不应调用") || len(q.requests) != 0 {
		t.Fatalf("unexpected model or price %q", got)
	}
}

func TestSingleAlternativeChoiceReceipt(t *testing.T) {
	e := quotedTierEngine()
	hearSingleAlternative(e)
	choice, clarify := e.comparedLiabilityOption(singleAlternativeChoice)
	if clarify || choice["三者险"] != "400万" || len(choice) != 1 {
		t.Fatalf("missing selection: %+v, clarify=%v", choice, clarify)
	}
	// A model can repeat the comparison or propose the wrong limit. Only the
	// exact option from the verified receipt may be staged.
	turn := &Turn{ID: "select", Transcript: singleAlternativeChoice}
	call := revisionCall(`{"config":{"三者险":"100万"}}`)
	call.ID = "select-call"
	before, version := e.memorySnapshot()
	_, reply := e.prepareQuoteRevision(turn, call)
	p := &pendingResponse{turn: turn, calls: []provider.ToolCall{call}, outputs: map[string]string{call.ID: reply}}
	staged := e.tools.quoteRevision
	if staged == nil || staged.Config["三者险"] != "400万" || !strings.Contains(e.quotePromptReply(p), "三者险按400万") {
		t.Fatal(reply)
	}
	if _, reply = e.prepareQuoteRevision(turn, revisionCall(confirmationArgs(staged.ID, "confirm"))); reply == "" || e.tools.quoteRevision != staged {
		t.Fatalf("same-turn confirmation: %s", reply)
	}
	after, v := e.memorySnapshot()
	if version != v || string(before) != string(after) || e.tools.async != 0 {
		t.Fatal("staging altered the quote")
	}
	approved, reply := e.prepareQuoteRevision(&Turn{ID: "later", Transcript: "确认报价。"}, revisionCall(confirmationArgs(staged.ID, "confirm")))
	if reply != "" || !strings.Contains(approved.Arguments, `"三者险":"400万"`) || !strings.Contains(approved.Arguments, `"车损险":true`) || strings.Contains(approved.Arguments, `"configs"`) {
		t.Fatalf("wrong confirmed payload %s, %s", approved.Arguments, reply)
	}
	if err := e.applyQuoteRevision(approved); err != nil {
		t.Fatal(err)
	}
	after, _ = e.memorySnapshot()
	if !strings.Contains(string(after), `"三者险":"400万"`) {
		t.Fatal("missing confirmed change")
	}
}
func TestSingleAlternativeChoiceFailsClosed(t *testing.T) {
	for name, bad := range map[string]func(*Engine){
		"draft only": func(e *Engine) {
			e.tools.quoteRevision = &pendingQuoteRevision{ID: "draft", Configs: []map[string]any{{"三者险": "400万"}}}
		},
		"other topic":     func(e *Engine) { e.requestedLiability.hear("请问医保外用药呢？", e.liabilityOptions()) },
		"wrong tier":      func(e *Engine) { e.requestedLiability.tiers = []string{"300万"} },
		"stale quote":     func(e *Engine) { e.tools.quoteTaskID = "new" },
		"stale plan":      func(e *Engine) { e.tools.lastResult.Request.QuotePlanVersion++ },
		"replacement":     func(e *Engine) { e.tools.latest["quote_total"] = "new" },
		"cut":             func(e *Engine) { e.tools.lastResultCut = true },
		"cancelled":       func(e *Engine) { e.tools.lastResult.Cancel() },
		"no confirmation": func(e *Engine) { e.tools.confirmedRevision = "" },
		"no completion":   func(e *Engine) { e.tools.lastResultComplete = false },
		"partial":         func(e *Engine) { e.tools.quoteDelivery.sections = []quoteSection{{Selected: true}} },
		"wrong draft":     func(e *Engine) { e.tools.quoteRevisionSerial++ },
		"input change":    func(e *Engine) { _, _ = e.tools.memory.Patch([]byte(`{"quote":{"三者险":"300万"}}`)) },
		"mixed": func(e *Engine) {
			e.tools.lastResult.Request.Arguments = []byte(`{"configs":[{"三者险":"400万","车损险":false}]}`)
		},
		"request only": func(e *Engine) { e.tools.lastResult.Result.Output = []byte(`{"status":"quote","total":100}`) },
		"bad price": func(e *Engine) {
			e.tools.lastResult.Result.Output = []byte(strings.Replace(tierReceipt, "1599", "null", 1))
		},
		"wrong variant": func(e *Engine) {
			e.tools.lastResult.Result.Output = []byte(strings.Replace(tierReceipt, `"change":{"三者险":"400万"}`, `"change":{"三者险":"300万"}`, 1))
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := quotedTierEngine()
			hearSingleAlternative(e)
			bad(e)
			if choice, clarify := e.comparedLiabilityOption(singleAlternativeChoice); choice != nil || !clarify {
				t.Fatalf("bad choice %v, clarify %v", choice, clarify)
			}
			ts := e.tools
			old, serial := ts.quoteRevision, ts.quoteRevisionSerial
			turn := &Turn{ID: "new", Transcript: singleAlternativeChoice}
			_, out := e.prepareQuoteRevision(turn, revisionCall(`{"config":{"三者险":"400万"}}`))
			if !strings.Contains(out, "information_only") || ts.quoteRevision != old || ts.quoteRevisionSerial != serial {
				t.Fatal(out)
			}
		})
	}
	for _, text := range []string{"选两百万。", "选四百万？", "如果选四百万呢？", "我不选四百万。", "选三百万还是四百万？", "四百万和三百万都选。", "选四百万，去掉车损。", "那就选四百万的吧，免赔额是什么？"} {
		e := quotedTierEngine()
		hearSingleAlternative(e)
		e.requestedLiability.hear(text, e.liabilityOptions())
		if choice, _ := e.comparedLiabilityOption(text); choice != nil {
			t.Fatalf("%q selected %+v", text, choice)
		}
	}
}

func TestSingleAlternativeReadbackRequiresSameReceipt(t *testing.T) {
	for name, change := range map[string]func(*Engine){
		"another source": func(e *Engine) { e.tools.quoteRevision.comparisonSource = nil },
		"stale source":   func(e *Engine) { e.tools.quoteTaskID = "replacement" },
		"new draft":      func(e *Engine) { e.tools.quoteRevisionSerial++ },
		"new delivery":   func(e *Engine) { e.tools.quoteDelivery.task = &tools.Task{} },
		"cut receipt":    func(e *Engine) { e.tools.lastResultCut = true },
	} {
		t.Run(name, func(t *testing.T) {
			e := quotedTierEngine()
			hearSingleAlternative(e)
			p := stagePromptTest(t, e, singleAlternativeChoice, `{"config":{"三者险":"400万"}}`)
			if e.quotePromptReply(p) == "" {
				t.Fatal("missing initial readback")
			}
			change(e)
			if got := e.quotePromptReply(p); got != "" {
				t.Fatalf("stale readback: %q", got)
			}
		})
	}
}

func TestSingleAlternativeBaseNeedsNoNewProposal(t *testing.T) {
	e := quotedTierEngine()
	hearSingleAlternative(e)
	const text = "好的，那我就选两百万那个方案。"
	e.requestedLiability.hear(text, e.liabilityOptions())
	if option, clarify := e.comparedLiabilityOption(text); option != nil || clarify {
		t.Fatalf("asked again about the verified current plan: %v %v tiers=%v", option, clarify, e.requestedLiability.tiers)
	}
}
