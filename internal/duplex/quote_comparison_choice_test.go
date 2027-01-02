package duplex

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/chuanmingliu/golive/internal/tools"
)

func comparisonChoiceEngine() *Engine {
	e := confirmationEngine()
	e.tools.quoteBrief = &tools.QuoteBrief{Plan: "motor", Plans: map[string]tools.QuoteSelectionSchema{
		"motor": {Options: map[string][]string{"三者险": {"100万", "200万", "300万", "400万"}, thirdPartyMedical: {"共享保额"}}},
	}}
	return e
}

func TestQuoteComparisonFollowedByChoice(t *testing.T) {
	for _, tc := range []struct{ comparison, choice, limit string }{
		{"你直接换成三百万或四百万吧。", "那就选三百万的吧。", "300万"},
		{"比较一百万和四百万。", "我选400万那档。", "400万"},
		{"比较一百万和四百万。", "我选四百万。请问，怎么称呼您？", "400万"},
		{"比较两百万和三百万。", "那就选两百万的吧。", "200万"},
	} {
		t.Run(tc.limit, func(t *testing.T) {
			e := comparisonChoiceEngine()
			options := e.liabilityOptions()
			hear := func(text string) { e.requestedLiability.hear(text, options) }
			stage := func(id, text, raw string) (provider.ToolCall, string) {
				hear(text)
				c, err := e.requestedLiability.constrain(revisionCall(raw), options)
				if err != nil {
					t.Fatal(err)
				}
				return e.prepareQuoteRevision(&Turn{ID: id, Transcript: text}, c)
			}
			hear("这三者险才两百万。")
			_, reply := stage("compare", tc.comparison, `{"config":{"三者险":"400万"}}`)
			p := e.tools.quoteRevision
			if !strings.Contains(reply, "awaiting_confirmation") || p == nil || len(p.Configs) != 2 {
				t.Fatal(reply)
			}
			confirmed, reply := stage("confirm", "没有，你先对比一下。", confirmationArgs(p.ID, "confirm"))
			if reply != "" {
				t.Fatal(reply)
			}
			if err := e.applyQuoteRevision(confirmed); err != nil {
				t.Fatal(err)
			}
			e.tools.lastResult.Request.Arguments = json.RawMessage(confirmed.Arguments)
			hear("你是哪家公司的？")
			e.history = []provider.Message{{Role: provider.RoleUser, Content: "你是哪家公司的？"}, {Role: provider.RoleAssistant, Content: "我是小翠。"}}
			before, v := e.memorySnapshot()
			hear(tc.choice)
			turn := &Turn{ID: "choose", Transcript: tc.choice}
			req := provider.LLMRequest{Tools: []json.RawMessage{json.RawMessage(`{}`)}}
			e.applyQuoteTurnPolicy(turn, &req)
			if req.ToolChoice == nil || !strings.Contains(req.Messages[0].Content, tc.limit) {
				t.Fatalf("choice was not routed: %+v", req)
			}
			// The model repeats the prior comparison. Only the selected option belongs in the revision.
			c, err := e.requestedLiability.constrain(confirmed, options)
			if err != nil {
				t.Fatal(err)
			}
			_, reply = e.prepareQuoteRevision(turn, c)
			p = e.tools.quoteRevision
			if tc.limit == "200万" {
				if !strings.Contains(reply, "unchanged") || p != nil {
					t.Fatalf("recalculated unchanged coverage: %s", reply)
				}
				return
			}
			if !strings.Contains(reply, "awaiting_confirmation") || p == nil || len(p.Configs) != 0 || p.Selection["三者险"] != tc.limit || p.Selection["车损险"] != true {
				t.Fatal(reply)
			}
			hear("医保外用药这种。")
			_, reply = stage("add", "都加上。", `{"config":{"医保外用药责任险-三者":"共享保额"}}`)
			p = e.tools.quoteRevision
			if !strings.Contains(reply, "awaiting_confirmation") || p == nil || p.Selection["三者险"] != tc.limit || p.Selection[thirdPartyMedical] != "共享保额" {
				t.Fatal(reply)
			}
			if after, version := e.memorySnapshot(); version != v || string(before) != string(after) {
				t.Fatal("mutated confirmed plan before consent")
			}
			final, reply := stage("approve", "确认报价。", confirmationArgs(p.ID, "confirm"))
			var args struct {
				Config  map[string]any
				Configs []map[string]any
			}
			if reply != "" || json.Unmarshal([]byte(final.Arguments), &args) != nil || len(args.Configs) != 0 || args.Config["三者险"] != tc.limit || args.Config["车损险"] != true || args.Config[thirdPartyMedical] != "共享保额" {
				t.Fatal(final.Arguments, reply)
			}
		})
	}
}

func TestQuoteComparisonNoImplicitChoice(t *testing.T) {
	for _, tc := range []struct{ context, text string }{
		{"", "选三百万吧。"},
		{"三者险三百万。", "选三百万吧。"},
		{"三者险三百万和四百万。", "我不选三百万。"},
		{"三者险三百万和四百万。", "小翠儿，我不选三百万那档。"},
		{"三者险三百万和四百万。", "小翠，我选三百万还是四百万？"},
		{"三者险三百万和四百万。", "小翠儿，我选三百万那档？"},
		{"", "小翠儿，我选三百万那档。"},
		{"", "那选三百万那一档，对了，你叫什么名字？"},
		{"三者险三百万和四百万。", "我不选三百万那档，对了，你叫什么名字？"},
		{"三者险三百万和四百万。", "选三百万吗，对了，你叫什么名字？"},
		{"三者险三百万和四百万。", "选三百万？对了，你叫什么名字？"},
		{"三者险三百万和四百万。", "选三百万还是四百万，对了，你叫什么名字？"},
		{"三者险三百万和四百万。", "选三百万，对了，你叫什么名字？先别改。"},
		{"三者险三百万和四百万。", "选三百万，对了，免赔额是什么意思？"},
		{"三者险三百万和四百万。", "那就选三百万还是四百万？"},
		{"三者险三百万和四百万。", "选三百万的吧？"},
		{"三者险三百万和四百万。", "三百万是不是最便宜？"},
		{"三者险三百万和四百万。", "选两百万。"},
		{"三者险三百万和五百万。", "那就选五百万吧。"},
		{"三者险三百万和四百万。医保外呢？", "选三百万吧。"},
	} {
		e := comparisonChoiceEngine()
		e.requestedLiability.hear(tc.context, e.liabilityOptions())
		e.requestedLiability.hear(tc.text, e.liabilityOptions())
		req := provider.LLMRequest{Tools: []json.RawMessage{json.RawMessage(`{}`)}}
		e.applyQuoteTurnPolicy(&Turn{ID: "choice", Transcript: tc.text}, &req)
		if req.ToolChoice != nil {
			t.Errorf("forced quote for %q after %q", tc.text, tc.context)
		}
	}
}

func TestQuoteAmbiguousNoMoreChanges(t *testing.T) {
	e := comparisonChoiceEngine()
	e.prepareQuoteRevision(&Turn{ID: "add"}, revisionCall(`{"config":{"三者险":"300万"}}`))
	p := e.tools.quoteRevision
	e.history = []provider.Message{{Role: provider.RoleAssistant, Content: "您还有别的要调整吗？"}}
	turn := &Turn{ID: "uncertain", Transcript: "不用你先那么算的。"}
	req := provider.LLMRequest{Tools: []json.RawMessage{json.RawMessage(`{}`)}}
	e.applyQuoteTurnPolicy(turn, &req)
	if req.ToolChoice != nil || len(req.Messages) == 0 || !strings.Contains(req.Messages[0].Content, "核实") {
		t.Fatal(req)
	}
	e.history = append(e.history, provider.Message{Role: provider.RoleUser, Content: turn.Transcript})
	for _, action := range []string{"confirm", "cancel"} {
		_, reply := e.prepareQuoteRevision(turn, revisionCall(confirmationArgs(p.ID, action)))
		if !strings.Contains(reply, "awaiting_confirmation") || e.tools.quoteRevision != p {
			t.Fatalf("%s lost pending plan: %s", action, reply)
		}
	}
	_, reply := e.prepareQuoteRevision(&Turn{ID: "stop", Transcript: "先不算了。"}, revisionCall(confirmationArgs(p.ID, "cancel")))
	if !strings.Contains(reply, "cancelled") {
		t.Fatal(reply)
	}
}

func TestQuoteComparisonRefusesAmbiguousDispatch(t *testing.T) {
	for _, text := range []string{"不选三百万。", "选三百万还是四百万？", "选三四百万。", "选三百万吗？", "选两百万。", "选五百万。", "那就选三百万吧。"} {
		e := comparisonChoiceEngine()
		e.requestedLiability.hear("三者险三百万和四百万。", e.liabilityOptions())
		e.prepareQuoteRevision(&Turn{ID: "compare"}, revisionCall(`{"configs":[{"三者险":"300万"},{"三者险":"300万","车损险":false},{"三者险":"400万"}]}`))
		p := e.tools.quoteRevision
		e.requestedLiability.hear(text, e.liabilityOptions())
		// Even the last affirmative choice is ambiguous: two policies share the same tier.
		_, reply := e.prepareQuoteRevision(&Turn{ID: "choose", Transcript: text}, revisionCall(confirmationArgs(p.ID, "confirm")))
		if !strings.Contains(reply, "information_only") || p != e.tools.quoteRevision {
			t.Errorf("%q dispatched or changed the comparison: %s", text, reply)
		}
	}
}

func TestQuoteComparisonSelectsMatchingVariant(t *testing.T) {
	e := comparisonChoiceEngine()
	e.requestedLiability.hear("三者险三百万和四百万。", e.liabilityOptions())
	e.prepareQuoteRevision(&Turn{ID: "compare"}, revisionCall(`{"configs":[{"三者险":"300万","车损险":false},{"三者险":"400万","车损险":true}]}`))
	p := e.tools.quoteRevision
	turn := &Turn{ID: "choose", Transcript: "选三百万的吧。"}
	e.requestedLiability.hear(turn.Transcript, e.liabilityOptions())
	_, reply := e.prepareQuoteRevision(turn, revisionCall(confirmationArgs(p.ID, "confirm")))
	next := e.tools.quoteRevision
	if !strings.Contains(reply, "awaiting_confirmation") || next == nil || next == p || next.Selection["车损险"] != false || next.Selection["三者险"] != "300万" {
		t.Fatal(reply)
	}
}

// Replay the ASR finals as separate caller turns. The tool arguments first omit
// a comparison tier, then replay both variants despite the caller's choice.
func TestQuoteComparisonSplitASRServerDispatch(t *testing.T) {
	t.Run("split", func(t *testing.T) {
		testQuoteComparisonDispatch(t, false, "你叫什么名字？", "那就选，三百万吧。", "三项都按共享保额，加上。")
	})
	t.Run("address_after_cut", func(t *testing.T) {
		testQuoteComparisonDispatch(t, true, "你叫什么名字？", "小翠儿，我选三百万那档。", "这三项都按共享保额加上，然后重新报个价。")
	})
	t.Run("choice_and_name", func(t *testing.T) {
		testQuoteComparisonDispatch(t, false, "", "那选三百万那一档，对了，你叫什么名字？", "这三类都按共享保额加上。")
	})
}

func testQuoteComparisonDispatch(t *testing.T, cut bool, separateQuestion, choiceText, addText string) {
	opts := quoteConfig()
	c := newCollector(opts.Cfg.ClientRate)
	q := &blockedRevisionQuote{requests: make(chan tools.Request, 4)}
	e := startQuoteEngine(t, opts, Deps{ASR: newTrailingASR(""), LLM: &quoteLLM{}, Emit: c.emit}, q)
	e.SeedMemory(map[string]any{"quote": map[string]any{"三者险": "200万", "车损险": true, "交强险": true}})
	e.post(func() {
		e.userOpen = true // leave speech continuations queued; inspect the server calls
		tool := e.tools.byName["quote_total"]
		tool.Speech = &tools.QuoteSpeech{ConfirmRevisions: true}
		e.tools.byName[tool.Name] = tool
		e.tools.quotedSelection = true
		e.tools.quoteBrief = &tools.QuoteBrief{Plan: "motor", Plans: map[string]tools.QuoteSelectionSchema{
			"motor": {Options: map[string][]string{"三者险": {"200万", "300万", "400万"}, thirdPartyMedical: {"共享保额"}, driverMedical: {"共享保额"}, passengerMedical: {"共享保额"}}},
		}}
	})
	type step struct {
		pending *pendingQuoteRevision
		forced  bool
	}
	run := func(text, args string) step {
		t.Helper()
		done := make(chan step, 1)
		e.post(func() {
			e.requestedLiability.hear(text, e.liabilityOptions())
			turn := e.tracker.Begin(text, false)
			e.commitTurn(turn)
			req := provider.LLMRequest{Tools: []json.RawMessage{json.RawMessage(`{}`)}}
			e.applyQuoteTurnPolicy(turn, &req)
			if args != "" {
				call := revisionCall(args)
				call.ID = "quote_" + turn.ID
				e.onServerCalls(backendJob{turn: turn}, []provider.ToolCall{call})
			} else {
				e.ensureUserRecorded(turn)
			}
			done <- step{e.tools.quoteRevision, req.ToolChoice != nil}
		})
		return <-done
	}
	run("我想比较一下，三者险。", "")
	comparison := run("三百万和，四百万，其他都不变，分别多少钱？", `{"config":{"三者险":"400万"}}`).pending
	if comparison == nil || len(comparison.Configs) != 2 {
		t.Fatalf("split comparison lost tiers: %+v", comparison)
	}
	run("没有其他调整了。", "")
	run("麻烦报一下。", confirmationArgs(comparison.ID, "confirm"))
	compared := revisionRequest(t, q)
	if !strings.Contains(string(compared.Memory), `"三者险":"200万"`) {
		t.Fatal("preview selected a policy", string(compared.Memory))
	}
	// The returned comparison refers to the exact arguments sent to the executor.
	e.post(func() {
		e.tools.lastResult = &tools.Task{Tool: e.tools.byName["quote_total"], Request: compared, Result: tools.Result{Output: json.RawMessage(`{"status":"quote"}`)}}
		e.tools.lastResultCut = cut
		if cut {
			e.tools.lastResultHeard = "三者险三百万的方案"
		}
	})
	if separateQuestion != "" {
		run(separateQuestion, "")
	}
	choice := run(choiceText, string(compared.Arguments))
	if !choice.forced || choice.pending == nil || len(choice.pending.Configs) != 0 || choice.pending.Config["三者险"] != "300万" {
		t.Fatalf("missing single choice: forced=%t pending=%+v", choice.forced, choice.pending)
	}
	run("医保外，用药怎么选？", "")
	added := run(addText, `{"config":{"医保外用药责任险-三者":"共享保额","医保外用药责任险-司机":"共享保额","医保外用药责任险-乘客":"共享保额"}}`).pending
	if added == nil || len(added.Config) != 4 || added.Config["三者险"] != "300万" {
		t.Fatalf("lost choice on rider addition: %+v", added)
	}
	run("没有了。", confirmationArgs(added.ID, "confirm"))
	final := revisionRequest(t, q)
	var args struct {
		Config  map[string]any
		Configs []map[string]any
	}
	if json.Unmarshal(final.Arguments, &args) != nil || len(args.Configs) != 0 || args.Config["三者险"] != "300万" || args.Config["车损险"] != true || args.Config["交强险"] != true {
		t.Fatal("changed original plan or lost selected tier", string(final.Arguments))
	}
	for _, rider := range []string{thirdPartyMedical, driverMedical, passengerMedical} {
		if args.Config[rider] != "共享保额" {
			t.Fatalf("missing %s: %s", rider, final.Arguments)
		}
	}
}

func TestQuoteComparisonLeadExpires(t *testing.T) {
	opts := []string{"300万", "400万"}
	for _, lead := range [][]string{{"我不想比较三者险。"}, {"我想比较一下，三者险。", "医保外用药呢？"}, {"我想比较一下，三者险。", "你叫什么名字？"}} {
		var r liabilityRequest
		for _, text := range lead {
			r.hear(text, opts)
		}
		r.hear("三百万和四百万。", opts)
		if len(r.tiers) != 0 {
			t.Errorf("new limits bound to unrelated context %v", lead)
		}
	}
	for _, text := range []string{"我不选，三百万。", "那就选，三百万吗？", "选，三百万还是四百万？"} {
		if tier := spokenComparisonChoice(text); tier != "" {
			t.Errorf("%q bound to %s", text, tier)
		}
	}
}
