package duplex

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/tools"
)

// A default quote displaces any earlier comparison. The new comparison
// followed a separate question naming the coverage, so the ASR cache has
// neither of its limits. Only the confirmed comparison can supply them.
func TestQuoteChoiceAfterDefaultAndSplitComparison(t *testing.T) {
	opts := quoteConfig()
	c := newCollector(opts.Cfg.ClientRate)
	q := &comparisonDispatchExecutor{requests: make(chan tools.Request, 4)}
	e := startQuoteEngine(t, opts, Deps{ASR: newTrailingASR(""), LLM: &oneDeltaLLM{text: "好的。"}, Emit: c.emit}, q)
	e.SeedMemory(map[string]any{"quote": map[string]any{"三者险": "200万", "车损险": true}})
	result := make(chan string, 1)
	hear := func(text string) { e.requestedLiability.hear(text, e.liabilityOptions()) }
	submit := func(text, args string) string {
		hear(text)
		turn := e.tracker.Begin(text, false)
		call := revisionCall(args)
		call.ID = "test_" + turn.ID
		out, _, _ := e.submitTask(backendJob{turn: turn}, call, e.tools.byName[call.Name])
		return out
	}
	next := func() tools.Request {
		t.Helper()
		if got := <-result; !strings.Contains(got, "running") {
			t.Fatal(got)
		}
		select {
		case req := <-q.requests:
			return req
		case <-time.After(3 * time.Second):
			t.Fatal("missing request")
			return tools.Request{}
		}
	}
	e.post(func() {
		tool := e.tools.byName["quote_total"]
		tool.Speech = &tools.QuoteSpeech{ConfirmRevisions: true}
		e.tools.byName[tool.Name] = tool
		e.tools.quotedSelection = true
		e.tools.quoteBrief = comparisonChoiceEngine().tools.quoteBrief
		options := e.tools.quoteBrief.Plans["motor"].Options
		options[driverMedical] = []string{"共享保额"}
		options[passengerMedical] = []string{"共享保额"}
		hear("默认方案，总价是多少？")
		hear("这个价里三者险是多少保额？")
		out := submit("那三百万和四百万，分别多少钱？", twoLimitArgs)
		if p := e.tools.quoteRevision; p != nil {
			out = submit("没有其他调整，就这三个保额比一下。", confirmationArgs(p.ID, "confirm"))
		}
		result <- out
	})
	if req := next(); !strings.Contains(string(req.Arguments), "configs") {
		t.Fatal(string(req.Arguments))
	}
	waitFor(t, "comparison delivery", 5*time.Second, func() bool {
		ready := make(chan bool, 1)
		e.post(func() { ready <- e.tools.lastResult != nil && !e.assistantHasFloor() })
		return <-ready
	})
	e.post(func() {
		hear("麻烦问一下你叫什么？")
		e.startSpeculativeTurn("那就选。")
		e.abandonSpeculation("the caller continued")
		e.startSpeculativeTurn("那就选，三百万的吧。")
		e.onFinalTranscript(nil, "那就选，三百万的吧。")
		p := e.tools.quoteRevision
		mem, _ := e.memorySnapshot()
		if p == nil || p.Config["三者险"] != "300万" || len(p.Configs) != 0 || !strings.Contains(string(mem), "200万") || e.tools.async != 1 {
			result <- revisionReply("missing_choice", string(mem), p)
			return
		}
		hear("医保外用药怎么选？")
		out := submit("三项都按共享保额加上。", `{"config":{"医保外用药责任险-三者":"共享保额","医保外用药责任险-司机":"共享保额","医保外用药责任险-乘客":"共享保额"}}`)
		if rev := e.tools.quoteRevision; rev != nil && rev.ID != p.ID && e.tools.async == 1 {
			out = submit("然后重新报个总价。", confirmationArgs(rev.ID, "confirm"))
		}
		result <- out
	})
	req := next()
	var args struct{ Config map[string]any }
	if json.Unmarshal(req.Arguments, &args) != nil || args.Config["三者险"] != "300万" || args.Config["车损险"] != true {
		t.Fatal(string(req.Arguments))
	}
	for _, rider := range []string{thirdPartyMedical, driverMedical, passengerMedical} {
		if args.Config[rider] != "共享保额" {
			t.Fatalf("missing %s: %s", rider, req.Arguments)
		}
	}
}

// Resolving a fresh comparison may re-enable a choice, never infer one.
// Issuing a new question about a different coverage during calculation
// must still invalidate the reference when the result arrives.
func TestQuoteChoiceFreshComparisonBoundaries(t *testing.T) {
	for _, tc := range []struct{ name, configs, later, text, want string }{
		{"another tier", twoLimitArgs, "", "我选四百万。", "400万"},
		{"three tiers", `{"configs":[{"三者险":"100万"},{"三者险":"300万"},{"三者险":"400万"}]}`, "", "我选一百万。", "100万"},
		{"unfinished", twoLimitArgs, "", "那就选。", ""},
		{"negated", twoLimitArgs, "", "我不选三百万。", ""},
		{"hypothetical", twoLimitArgs, "", "如果选三百万要多少钱？", ""},
		{"question", twoLimitArgs, "", "选三百万的吧？", ""},
		{"alternatives", twoLimitArgs, "", "我选三百万还是四百万？", ""},
		{"not offered", twoLimitArgs, "", "选一百万。", ""},
		{"later topic", twoLimitArgs, "医保外用药怎么选？", "我选三百万。", ""},
		{"different subjects", `{"configs":[{"三者险":"300万","车损险":false},{"三者险":"400万"}]}`, "", "选三百万。", ""},
		{"same amount twice", `{"configs":[{"三者险":"300万"},{"三者险":"300万"}]}`, "", "选三百万。", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := comparisonChoiceEngine()
			hear := func(s string) { e.requestedLiability.hear(s, e.liabilityOptions()) }
			hear("默认方案总价是多少？")
			_, reply := e.prepareQuoteRevision(&Turn{ID: "stage", Transcript: "帮我比较一下。"}, revisionCall(tc.configs))
			p := e.tools.quoteRevision
			if p == nil {
				t.Fatal(reply)
			}
			call, reply := e.prepareQuoteRevision(&Turn{ID: "ok", Transcript: "确认报价。"}, revisionCall(confirmationArgs(p.ID, "confirm")))
			if reply != "" {
				t.Fatal(reply)
			}
			if tc.later != "" {
				hear(tc.later)
			}
			last := e.tools.lastResult
			last.ID, e.tools.quoteTaskID = "fresh", "fresh"
			e.tools.quoteTaskRevision = e.tools.quoteRevisionSerial
			last.Request.Arguments = json.RawMessage(call.Arguments)
			last.Request.Memory, last.Request.MemoryVersion = e.memorySnapshot()
			last.Request.QuotePlanVersion = e.quotePlanVersion("quote_total")
			hear(tc.text)
			choice, _ := e.comparedLiabilityOption(tc.text)
			got, _ := choice["三者险"].(string)
			if got != tc.want {
				t.Fatalf("choice for %q = %v, want %q", tc.text, choice, tc.want)
			}
		})
	}
}
