package duplex

import (
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/chuanmingliu/golive/internal/tools"
)

func TestDefaultQuoteAfterPriceClarification(t *testing.T) {
	opts := quoteConfig()
	c := newCollector(opts.Cfg.ClientRate)
	e := startQuoteEngine(t, opts, Deps{ASR: newTrailingASR(""), LLM: &quoteLLM{}, Emit: c.emit}, &statusQuote{status: "quote", dflt: true, delay: time.Millisecond})
	e.post(func() {
		e.tools.quoteBrief = &tools.QuoteBrief{Plan: "saved", Default: map[string]any{"三者险": "200万"}}
		e.history = append(e.history, provider.Message{Role: provider.RoleUser, Content: "多少天？"}, provider.Message{Role: provider.RoleAssistant, Content: "交强险和商业险都是一年期保障。"})
		if e.handleExplicitQuote("多少天？") {
			t.Error("treated a duration as money")
		}
		const question = "我知道，我说多少钱。"
		if !e.handleExplicitQuote(question) {
			t.Error("price clarification did not start the saved default quote")
			return
		}
		task := e.tools.tasks[e.pendingQuoteID()]
		if task == nil || task.Tool.Name != "quote_total" || string(task.Request.Arguments) != "{}" {
			t.Errorf("wanted a default request with no overrides, got %+v", task)
		}
		if e.handleExplicitQuote(question) || e.tools.async != 1 {
			t.Error("duplicate pricing while initial quote is pending")
		}
	})
	probeBarrier(e)
}

func TestDefaultQuoteIntentBoundaries(t *testing.T) {
	e := confirmationEngine()
	e.tools.lastResult = nil
	e.tools.memory = tools.NewMemory(nil)
	e.tools.quoteBrief = &tools.QuoteBrief{Plan: "saved", Default: map[string]any{"三者险": "200万"}}
	e.history = []provider.Message{{Role: provider.RoleUser, Content: "你是？"}, {Role: provider.RoleUser, Content: "嗯。\n多少天？"}}
	for _, input := range []string{"我知道我说多少钱。", "那你报价多少钱？", "请问一下车险一年多少钱？", "默认方案的保费是多少？", "总保费多少？", "多少钱？", "我问的是多少钱？"} {
		if !e.canQuoteDefault(input) {
			t.Errorf("missed opening price request %q", input)
		}
	}
	for _, input := range []string{"多少天？", "多少钱一天？", "多少？", "保额多少？", "免赔额是什么意思？", "理赔能赔多少钱？", "三者险多少钱？", "微信报价多少钱？", "修车多少钱？", "不要报价", "我说三者改四百万多少钱？", "多少钱，先别算。", "改成默认方案多少钱？", "多少钱？跟最低档差多少？"} {
		if e.canQuoteDefault(input) {
			t.Errorf("unexpected default request %q", input)
		}
	}
	for _, prior := range []string{"车损险。", "加上医保外。", "给我推荐一台冰箱。", "三者调四百万。"} {
		e.history = []provider.Message{{Role: provider.RoleUser, Content: prior}}
		if e.canQuoteDefault("多少钱？") {
			t.Errorf("ignored earlier topic %q", prior)
		}
	}
}

func TestDefaultQuoteIntentRequiresEligibleSavedPlan(t *testing.T) {
	for _, kind := range []string{"missing plan", "empty defaults", "no selection", "unknown plan", "custom selection", "prior result", "confirmed", "revision", "unresolved", "pending", "limit"} {
		t.Run(kind, func(t *testing.T) {
			e := confirmationEngine()
			ts := e.tools
			ts.memory = tools.NewMemory(nil)
			ts.quoteBrief = &tools.QuoteBrief{Plan: "saved", Default: map[string]any{"车损险": true}}
			if kind != "prior result" {
				ts.lastResult = nil
			}
			switch kind {
			case "missing plan":
				ts.quoteBrief = nil
			case "empty defaults":
				ts.quoteBrief.Default = nil
			case "no selection":
				ts.quoteBrief.Default["车损险"] = false
			case "unknown plan":
				ts.memory = tools.NewMemory(map[string]any{"quote_plan": "unavailable"})
			case "custom selection":
				ts.memory = tools.NewMemory(map[string]any{"quote": map[string]any{"车损险": false}})
			case "confirmed":
				ts.quotedSelection = true
			case "revision":
				ts.quoteRevision = &pendingQuoteRevision{ID: "revision"}
			case "unresolved":
				ts.unresolvedQuoteRequests = []unresolvedQuoteRequest{{ID: "change"}}
			case "pending":
				ts.latest = map[string]string{"quote_total": "task"}
				ts.tasks = map[string]*tools.Task{"task": {ID: "task"}}
			case "limit":
				e.requestedLiability.tiers = []string{"400万"}
			}
			if e.canQuoteDefault("我知道，我说多少钱。") {
				t.Error("bypassed active quote or missing saved plan")
			}
		})
	}
}

func TestDefaultQuoteIntentSplitASR(t *testing.T) {
	e := confirmationEngine()
	e.tools.lastResult = nil
	e.tools.memory = tools.NewMemory(nil)
	e.tools.quoteBrief = &tools.QuoteBrief{Plan: "saved", Default: map[string]any{"三者险": "200万"}}
	e.history = []provider.Message{{Role: provider.RoleUser, Content: "车险是保多少天？"}, {Role: provider.RoleAssistant, Content: "一年。"}, {Role: provider.RoleUser, Content: "我知道。"}, {Role: provider.RoleAssistant, Content: "您"}}
	if !e.canQuoteDefault("我说多少钱？") {
		t.Error("missed the caller's split repair")
	}
	e.history[2].Content = "我知道啊。"
	if !e.canQuoteDefault("我说多少钱？") || !e.canQuoteDefault("我知道啊，我说多少钱？") {
		t.Error("sentence-final particle defeated saved pricing")
	}
	e.lastCommitted = &Turn{ID: "prior", Transcript: "三者险"}
	if e.canQuoteDefault("多少钱？") {
		t.Error("treated an unrecorded item and a trailing amount question as a plan price")
	}
}

func TestDefaultPriceAnswersInterruptedInvitation(t *testing.T) {
	opts := quoteConfig()
	opts.Cfg.Duplex.InterruptionRecovery = true
	c := newCollector(opts.Cfg.ClientRate)
	e := startQuoteEngine(t, opts, Deps{ASR: newTrailingASR(""), LLM: &quoteLLM{}, Emit: c.emit}, &statusQuote{status: "quote", dflt: true, delay: time.Millisecond})
	e.post(func() {
		e.tools.quoteBrief = &tools.QuoteBrief{Plan: "saved", Default: map[string]any{"车损险": true}}
		e.history = []provider.Message{{Role: provider.RoleUser, Content: "车险是保多少天？"}, {Role: provider.RoleAssistant, Content: "一年。"}, {Role: provider.RoleUser, Content: "我知道。"}, {Role: provider.RoleAssistant, Content: "您"}}
		e.pendingInterruption = &live.InterruptionContext{ItemID: "invite", Request: "我知道啊。", Segment: "您还有哪儿想了解的？"}
		if !e.handleExplicitQuote("我说多少钱？") || e.pendingQuoteID() == "" {
			t.Error("did not price the saved plan")
			return
		}
		if e.pendingInterruption != nil || e.obligations.pending() || e.quoteFollowup != nil {
			t.Error("requeued an invitation already answered by the caller")
		}
	})
	probeBarrier(e)
}

func TestPriceInvitationPreservesSubstantiveAnswers(t *testing.T) {
	for _, cp := range []*live.InterruptionContext{
		{Request: "我知道。", Segment: "保障期限是一整年。"},
		{Request: "说说有哪些保障。", Segment: "您还有哪儿想了解的？"},
		{Request: "我知道。", Segment: "您还有哪儿想了解的？", Draft: "还有一项附加险。"},
	} {
		e := &Engine{pendingInterruption: cp}
		next := &Turn{interruption: cp}
		e.consumePriceInvitation(next)
		if next.interruption != cp || e.pendingInterruption != cp {
			t.Fatalf("lost substantive answer %+v", cp)
		}
	}
}

func TestAcceptedDurationBeforePrice(t *testing.T) {
	for _, tc := range []struct {
		request, completed, next string
		wantRetry                bool
	}{
		{"车险是保多少天？", "车险都是一年期的，", "我知道。", false},
		{"保多久？", "保险期限是十二个月。", "我明白了啊。", false},
		{"车险保多久？", "保一年。", "我知道啊，我说多少钱？", false},
		{"车险是保多少天？", "", "我知道。", true},
		{"保险保多久？", "我帮您看看，", "知道了。", true},
		{"保多久？", "我先确认一下是不是一年。", "我知道。", true},
		{"保多久？", "保一年。", "嗯。", true},
		{"保多久？", "保一年。", "我知道，继续讲。", true},
		{"保多久？", "保一年。", "我知道吗？", true},
		{"保多久？", "保一年。", "我不知道。", true},
		{"车险保多久，怎么续？", "保一年。", "我知道。", true},
		{"解释下保险费和期限的关系？", "保一年。", "我知道。", true},
	} {
		cp := &live.InterruptionContext{Request: tc.request, Completed: tc.completed, Segment: "今天正好可以报价。"}
		if got := needsSeparateAnswer(cp, NormalizePhrase(tc.next)); got != tc.wantRetry {
			t.Errorf("retry=%v for %q / %q / %q", got, tc.request, tc.completed, tc.next)
		}
	}
}

func TestPriceRequestFulfillsOfferOnly(t *testing.T) {
	for _, tc := range []struct {
		request, segment, draft string
		fulfilled               bool
	}{
		{"我知道。", "好嘞，那咱们看下报价，", "", true},
		{"我明白了。", "好，我帮您算一下", "保费。", true},
		{"嗯。", "那我们看看价格吧。", "", true},
		{"好。", "我给您算个报价。", "", true},
		{"我知道。", "那咱们看下报价，", "车损险是保自己车的。", false},
		{"我知道。", "那咱们看下报价里的保额。", "", false},
		{"我知道。", "我给您算一下三者险的保费。", "", false},
		{"我知道。", "先不算保费。", "", false},
		{"说说保额。", "我帮您算一下保费。", "", false},
	} {
		cp := &live.InterruptionContext{Request: tc.request, Segment: tc.segment, Draft: tc.draft}
		e := &Engine{pendingInterruption: cp}
		next := &Turn{interruption: cp}
		e.consumePriceInvitation(next)
		if (next.interruption == nil) != tc.fulfilled || next.interruption != e.pendingInterruption {
			t.Errorf("request %q, offer %q, draft %q: fulfilled=%v, want %v", tc.request, tc.segment, tc.draft, next.interruption == nil, tc.fulfilled)
		}
	}
}

func TestExplicitSavedPriceAfterProcedure(t *testing.T) {
	e := confirmationEngine()
	e.tools.lastResult = nil
	e.tools.memory = tools.NewMemory(nil)
	e.tools.quoteBrief = &tools.QuoteBrief{Plan: "saved", Default: map[string]any{"三者险": "200万"}}
	e.history = []provider.Message{
		{Role: provider.RoleUser, Content: "那后面怎么购买？"},
		{Role: provider.RoleAssistant, Content: checkoutSteps},
		{Role: provider.RoleUser, Content: "我说怎么，购买。"},
		{Role: provider.RoleAssistant, Content: checkoutHelp[1]},
	}
	for _, q := range []string{"先按默认方案，报个总价吧。", "好的，先按默认方案给我算一下保费。", "帮我按这份默认方案报价。"} {
		if !e.canQuoteDefault(q) {
			t.Errorf("missed %q", q)
		}
	}
	for _, q := range []string{"多少钱？", "先按默认方案。", "不要按默认方案报价。", "默认方案。", "按默认方案报个总价，另外怎么买？", "如果按默认方案报价呢？", "先按默认方案，报个总价吧，等等。"} {
		if e.canQuoteDefault(q) {
			t.Errorf("accepted ambiguous %q", q)
		}
	}
	for _, q := range []string{"先不报价。", "我还要加项目。", "三者险四百万。", "我说不要买。", "对比一下。"} {
		e.history = []provider.Message{{Role: provider.RoleUser, Content: q}}
		if e.canQuoteDefault("按默认方案报个总价。") {
			t.Errorf("ignored %q", q)
		}
	}
	e.history = nil
	e.tools.memory = tools.NewMemory(map[string]any{"quote": map[string]any{"车损险": false}})
	if e.canQuoteDefault("先按默认方案报个价吧。") {
		t.Fatal("ignored saved changes")
	}
}
