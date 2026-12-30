package duplex

import (
	"encoding/json"
	"strings"
	"testing"
)

const tierReceipt = `{
  "status":"quote","compare":true,"currency":"CNY","total":1399.7,
  "selection":{"三者险":"200万","车损险":true},
  "lines":[{"coverage":"三者险","choice":"200万","premium":155},{"coverage":"车损险","premium":1244.7}],
  "variants":[{"total":1599,"change":{"三者险":"400万"},
    "selection":{"三者险":"400万","车损险":true},
    "lines":[{"coverage":"三者险","choice":"400万","premium":354.3},{"coverage":"车损险","premium":1244.7}]}]
}`

func quotedTierEngine() *Engine {
	e := comparisonChoiceEngine()
	e.opts.Cfg.Duplex.QuoteInterruptionRecovery = true
	ts := e.tools
	task := ts.lastResult
	task.ID = "compare"
	task.Request.Arguments = json.RawMessage(`{"configs":[{"三者险":"400万"}]}`)
	task.Request.Memory, task.Request.MemoryVersion = e.memorySnapshot()
	task.Request.QuotePlanVersion = e.quotePlanVersion("quote_total")
	task.Result.Output = json.RawMessage(tierReceipt)
	ts.lastResultComplete = true
	ts.latest = map[string]string{}
	ts.quoteTaskID = task.ID
	ts.quoteRevisionSerial = 2
	ts.quoteTaskRevision = 2
	ts.confirmedRevision = "revision-2"
	ts.quoteDelivery = &quoteDelivery{task: task, status: "complete"}
	return e
}

func TestRepeatComparedTierTotal(t *testing.T) {
	for _, tc := range []struct{ question, want string }{
		{"两百万那个，总价是多少来着？", "三者险200万这档，总保费是1399.7元。"},
		{"四百万那档的总保费多少钱？", "三者险400万这档，总保费是1599元。"},
		{"请问三者险400万，总价多少？", "三者险400万这档，总保费是1599元。"},
	} {
		e := quotedTierEngine()
		m, v := e.memorySnapshot()
		turn := &Turn{ID: "ask", Transcript: tc.question}
		got := e.directQuoteReply(turn)
		if got != tc.want {
			t.Errorf("%q = %q, want %q", tc.question, got, tc.want)
		}
		if e.newQuoteSpeechGuard(turn).push(got, true) != tc.want {
			t.Errorf("guard changed %q", got)
		}
		after, version := e.memorySnapshot()
		if v != version || string(after) != string(m) || e.tools.quoteRevision != nil || e.tools.async != 0 || turn.ackOnly {
			t.Fatal("read-only question changed pricing state")
		}
	}
}

func TestRepeatComparedTierRejectsAdjacentIntent(t *testing.T) {
	for _, ask := range []string{"我选四百万那档。", "保险金额200万是多少钱？", "如果改到四百万，保费多少？", "三百万那个，总价是多少来着？", "上次两百万那个总价多少？", "四百万那个总价多少，再加个险。", "四百万那个总价多少，医保外用药呢？", "四百万和两百万总价多少？", "不要四百万总价多少？", "两百万那个，保费是多少？", "两百万那个，最多能赔多少？", "两百万那个，总价是多少来着？再帮我报一下。", "两百万那个，总价是？", "三者险200万保费多少？", "二百、四百万总价多少？", "20.0万总价多少？"} {
		if got := quotedTierEngine().directQuoteReply(&Turn{Transcript: ask}); got != "" {
			t.Errorf("%q got %q", ask, got)
		}
	}
}

func TestRepeatComparedTierRequiresFullReceipt(t *testing.T) {
	for _, tc := range []struct{ from, to string }{
		{"CNY", "USD"}, {"1399.7", "null"}, {"1599", "null"}, {"1599", "-3"},
		{"\"compare\":true", "\"compare\":false"},
		{"\"change\":", "\"error\":\"missing\",\"change\":"},
		{"\"change\":", "\"skipped\":[\"车损险\"],\"change\":"},
		{"\"change\":", "\"same\":true,\"change\":"},
		{"\"400万\",\"车损险\":true", "\"400万\",\"车损险\":false"},
		{"\"change\":{\"三者险\":\"400万\"}", "\"change\":{\"三者险\":\"300万\"}"},
		{"\"choice\":\"400万\"", "\"choice\":\"300万\""},
		{"\"premium\":354.3", "\"premium\":null"},
	} {
		e := quotedTierEngine()
		bad := strings.Replace(tierReceipt, tc.from, tc.to, 1)
		if bad == tierReceipt || !json.Valid([]byte(bad)) {
			t.Fatal(tc)
		}
		e.tools.lastResult.Result.Output = []byte(bad)
		if got := e.directQuoteReply(&Turn{Transcript: "两百万那个，总价是多少来着？"}); got != "" {
			t.Errorf("unsafe receipt %+v got %q", tc, got)
		}
	}
}
func TestRepeatComparedTierCurrentReceiptOnly(t *testing.T) {
	for name, change := range map[string]func(*Engine){
		"later rider":      func(e *Engine) { e.requestedLiability.hear("医保外用药怎么选？", e.liabilityOptions()) },
		"uncertain":        func(e *Engine) { e.requestedLiability.restricted = true },
		"paused":           func(e *Engine) { e.tools.quoteDelivery.status = "paused" },
		"cancelled":        func(e *Engine) { e.tools.lastResult.Cancel() },
		"awaiting consent": func(e *Engine) { e.tools.quoteRevision = &pendingQuoteRevision{} },
		"partial":          func(e *Engine) { e.tools.lastResultComplete = false },
		"cut":              func(e *Engine) { e.tools.lastResultCut = true },
		"no confirmation":  func(e *Engine) { e.tools.confirmedRevision = "" },
		"wrong task":       func(e *Engine) { e.tools.quoteTaskID = "other" },
		"new task":         func(e *Engine) { e.tools.latest["quote_total"] = "new" },
		"new draft":        func(e *Engine) { e.tools.quoteRevisionSerial++ },
		"other plan":       func(e *Engine) { e.tools.lastResult.Request.QuotePlanVersion++ },
		"new memory":       func(e *Engine) { _, _ = e.tools.memory.Patch([]byte(`{"quote":{"三者险":"100万"}}`)) },
		"subset only":      func(e *Engine) { e.tools.quoteDelivery.sections = []quoteSection{{Selected: true, Complete: true}, {}} },
		"mixed": func(e *Engine) {
			e.tools.lastResult.Request.Arguments = []byte(`{"configs":[{"三者险":"400万","车损险":false}]}`)
		},
		"missing variant": func(e *Engine) {
			e.tools.lastResult.Request.Arguments = []byte(`{"configs":[{"三者险":"400万"},{"三者险":"100万"}]}`)
		},
		"ambiguous": func(e *Engine) {
			e.tools.lastResult.Request.Arguments = []byte(`{"configs":[{"三者险":"400万"},{"三者险":"400万"}]}`)
		},
		"no comparison": func(e *Engine) { e.tools.lastResult.Request.Arguments = []byte(`{"config":{"三者险":"400万"}}`) },
		"default":       func(e *Engine) { e.tools.quoteBaseDefault = true },
	} {
		t.Run(name, func(t *testing.T) {
			e := quotedTierEngine()
			change(e)
			if got := e.directQuoteReply(&Turn{Transcript: "两百万那个，总价是多少来着？"}); got != "" {
				t.Fatal(got)
			}
		})
	}
}

func TestRepeatComparedTierFreshConfirmation(t *testing.T) {
	e := comparisonChoiceEngine()
	e.opts.Cfg.Duplex.QuoteInterruptionRecovery = true
	hear := func(text string) { e.requestedLiability.hear(text, e.liabilityOptions()) }
	hear("默认方案总价多少？")
	if err := e.applyQuoteRevision(revisionCall(`{"config":{"三者险":"300万"}}`)); err != nil {
		t.Fatal(err)
	}
	const request = "那四百万的也帮我算一下，其他都不变。"
	hear(request)
	_, reply := e.prepareQuoteRevision(&Turn{ID: "ask", Transcript: request}, revisionCall(`{"configs":[{"三者险":"400万"}]}`))
	ts := e.tools
	if ts.quoteRevision == nil || !e.requestedLiability.displaced {
		t.Fatal(reply)
	}
	id := ts.quoteRevision.ID
	confirm := revisionCall(confirmationArgs(id, "confirm"))
	call, reply := e.prepareQuoteRevision(&Turn{ID: "approve", Transcript: "就这个。"}, confirm)
	if reply != "" || e.requestedLiability.displaced {
		t.Fatalf("comparison still displaced after confirmation: %s", reply)
	}
	task := ts.lastResult
	task.ID = "compare"
	task.Request.Arguments = []byte(call.Arguments)
	task.Request.Memory, task.Request.MemoryVersion = e.memorySnapshot()
	task.Request.QuotePlanVersion = e.quotePlanVersion("quote_total")
	task.Result.Output = []byte(strings.ReplaceAll(tierReceipt, "200万", "300万"))
	ts.lastResultComplete = true
	ts.latest = map[string]string{}
	ts.quoteTaskID = task.ID
	ts.quoteTaskRevision = ts.quoteRevisionSerial
	ts.quoteDelivery = &quoteDelivery{task: task, status: "complete"}
	question := &Turn{ID: "askagain", Transcript: "三百万那个，总价是多少来着？"}
	if got := e.directQuoteReply(question); got != "三者险300万这档，总保费是1399.7元。" {
		t.Fatalf("total for selected base %q", got)
	}
	hear("医保外用药怎么选？")
	_, _ = e.prepareQuoteRevision(&Turn{ID: "repeat", Transcript: "就这个。"}, confirm)
	if !e.requestedLiability.displaced || e.directQuoteReply(question) != "" {
		t.Fatal("duplicate confirmation revived an old topic")
	}
}
