package duplex

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/chuanmingliu/golive/internal/tools"
)

const twoLimitArgs = `{"configs":[{"三者险":"300万"},{"三者险":"400万"}]}`

func stagePromptTest(t *testing.T, e *Engine, text, args string) *pendingResponse {
	t.Helper()
	turn := &Turn{ID: "request", Transcript: text}
	call := revisionCall(args)
	call.ID = "stage"
	_, out := e.prepareQuoteRevision(turn, call)
	if !strings.Contains(out, quoteRevisionSaved) {
		t.Fatal(out)
	}
	return &pendingResponse{turn: turn, calls: []provider.ToolCall{call}, outputs: map[string]string{"stage": out}}
}

func TestQuotePromptReply(t *testing.T) {
	for _, tc := range []struct{ text, args, readback string }{
		{"三者险改成四百万。", `{"config":{"三者险":"400万"}}`, "三者险按400万"},
		{"那就选三百万的吧。", twoLimitArgs, "三者险按300万"},
		{"请比较一下三者险三百万和四百万，其他不变。", twoLimitArgs, "三者险对比300万和400万两档"},
		{"没有其他调整，就按三百万和四百万两档报。", twoLimitArgs, "三者险对比300万和400万两档"},
		{"我想比较一下三者险，三百万和四百万。", twoLimitArgs, "三者险对比300万和400万两档"},
		{"对比三者险400万跟300万。", twoLimitArgs, "三者险对比400万和300万两档"},
	} {
		t.Run(tc.text, func(t *testing.T) {
			e := comparisonChoiceEngine()
			e.tools.lastResult.Request.Arguments = json.RawMessage(twoLimitArgs)
			e.requestedLiability.hear("三者险三百万和四百万", e.liabilityOptions())
			e.requestedLiability.hear(tc.text, e.liabilityOptions())
			before, v := e.memorySnapshot()
			p := stagePromptTest(t, e, tc.text, tc.args)
			got := e.quotePromptReply(p)
			if got != tc.readback+"，还有其他保障要调整吗？" {
				t.Fatalf("got %q", got)
			}
			e.history = []provider.Message{{Role: provider.RoleAssistant, Content: got}}
			if !e.callerApprovesQuote("没有。", e.tools.quoteRevision) {
				t.Fatal("no-more-changes question not recognized")
			}
			if after, ver := e.memorySnapshot(); string(after) != string(before) || ver != v || e.tools.quoteRevision == nil || e.tools.confirmedRevision != "" {
				t.Fatal("readback committed an unconfirmed quote")
			}
		})
	}
}

func TestQuotePromptReplyDefersToModel(t *testing.T) {
	for _, tc := range []string{"partial", "interruption", "wrong status", "other tool", "wrong turn", "changed memory", "missing catalog", "medical", "unresolved", "extra edit", "missing option", "different pair", "additional question", "ambiguous choice", "waiting answer"} {
		t.Run(tc, func(t *testing.T) {
			e := comparisonChoiceEngine()
			p := stagePromptTest(t, e, "比较三者险三百万和四百万。", twoLimitArgs)
			rev := e.tools.quoteRevision
			switch tc {
			case "partial":
				p.turn.Response = "三者险"
			case "interruption":
				p.turn.interruption = &live.InterruptionContext{}
			case "wrong status":
				p.outputs["stage"] = revisionReply("awaiting_confirmation", clarifyQuoteReply, rev)
			case "other tool":
				p.calls = append(p.calls, revisionCall("{}"))
			case "wrong turn":
				p.turn.ID = "another"
			case "changed memory":
				e.tools.memory.Patch([]byte(`{"vehicle":{"value":80000}}`))
			case "missing catalog":
				e.tools.quoteBrief = nil
			case "medical":
				rev.NeedsMedical = true
			case "unresolved":
				e.tools.unresolvedQuoteRequests = []unresolvedQuoteRequest{{ID: "change"}}
			case "extra edit":
				rev.Configs[0]["车损险"] = false
			case "missing option":
				rev.Configs[0]["三者险"] = "500万"
			case "different pair":
				p.turn.Transcript = "比较三者险一百万和四百万。"
			case "additional question":
				p.turn.Transcript = "比较三者险三百万和四百万，免赔额是什么意思？"
			case "ambiguous choice":
				p.turn.Transcript = "那就选三百万的吧？"
			case "waiting answer":
				e.waitingAnswer = &toolWaitingAnswer{caller: p.turn}
			}
			if tc != "wrong status" {
				p.outputs["stage"] = revisionReply("awaiting_confirmation", quoteRevisionSaved, rev)
			}
			if got := e.quotePromptReply(p); got != "" {
				t.Fatalf("unexpected direct reply %q", got)
			}
		})
	}
}

func TestQuotePromptShorthandNeedsPriorComparison(t *testing.T) {
	e := comparisonChoiceEngine()
	p := stagePromptTest(t, e, "那就选三百万的吧。", `{"config":{"三者险":"300万"}}`)
	if got := e.quotePromptReply(p); got != "" {
		t.Fatal("no preceding comparison", got)
	}
}

func TestQuotePromptContinuationSkipsModel(t *testing.T) {
	opts := quoteConfig()
	c := newCollector(opts.Cfg.ClientRate)
	q := &blockedRevisionQuote{requests: make(chan tools.Request, 1)}
	e := startQuoteEngine(t, opts, Deps{ASR: newTrailingASR("x"), LLM: &oneDeltaLLM{text: "模型接管。"}, Emit: c.emit}, q)
	e.SeedMemory(map[string]any{"quote": map[string]any{"三者险": "200万"}})
	e.post(func() {
		tool := e.tools.byName["quote_total"]
		tool.Speech = &tools.QuoteSpeech{ConfirmRevisions: true}
		e.tools.byName[tool.Name] = tool
		e.tools.quoteBrief = comparisonChoiceEngine().tools.quoteBrief
		e.tools.lastResult = &tools.Task{Tool: tool, Result: tools.Result{Output: json.RawMessage(`{"status":"quote"}`)}}
		turn := e.tracker.Begin("三者险换成三百万。", false)
		e.commitTurn(turn)
		call := revisionCall(`{"config":{"三者险":"300万"}}`)
		call.ID = "change"
		out, _, _ := e.submitTask(backendJob{turn: turn}, call, e.confirmationTool(tool, call))
		e.startContinuation(&pendingResponse{delegationID: "revision", createdAt: time.Now(), turn: turn, calls: []provider.ToolCall{call}, outputs: map[string]string{call.ID: out}})
	})
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end) && !strings.ContainsAny(c.allOutput(), "。？"); {
		time.Sleep(10 * time.Millisecond)
	}
	if got := c.allOutput(); got != "三者险按300万，还有其他保障要调整吗？" {
		t.Fatalf("unexpected continuation: %q", got)
	}
	if len(q.requests) > 0 {
		t.Fatal("started pricing before caller approval")
	}
}

func TestForegroundReadbackSettlesOnlyTheStagedLimit(t *testing.T) {
	for _, tc := range []struct {
		request, spoken string
		settled         bool
	}{
		{"那三者险改成三百万。", "三者险调到三百万，其他保障不变，这样对吗？", true},
		{"三者险改成三百万。", "三者险按300万，还有别的要调整吗？", true},
		{"三者险改成三百万。", "三者险调到四百万，其他保障不变，这样对吗？", false},
		{"三者险改成三百万。", "三者险调到三百万，", false},
		{"三者险改成三百万。", "其他保障不变，这样对吗？", false},
		{"三者险改成三百万，免赔额是什么意思？", "三者险调到三百万，这样对吗？", false},
	} {
		e := comparisonChoiceEngine()
		stagePromptTest(t, e, "三者险改成三百万。", `{"config":{"三者险":"300万"}}`)
		cp := &live.InterruptionContext{ItemID: "readback", Request: tc.request, Segment: "三者险按300万，"}
		e.enqueueSpeech(live.InterruptionContext{ItemID: "other", Request: "免赔额是什么意思？"})
		e.enqueueSpeech(*cp)
		e.finishObligation(&Turn{ID: "follow", Transcript: "其他。", interruption: cp}, tc.spoken)
		if (len(e.obligations.stack) == 1) != tc.settled || e.obligations.stack[0].checkpoint.ItemID != "other" || e.tools.quoteRevision == nil {
			t.Errorf("wrong receipt for %q -> %q", tc.request, tc.spoken)
		}
	}
}

func TestQuotePromptSharedMedicalReadback(t *testing.T) {
	const request = "这三项都按共享保额加上，然后重新报个价。"
	const riders = `{"config":{"医保外用药责任险-三者":"共享保额","医保外用药责任险-司机":"共享保额","医保外用药责任险-乘客":"共享保额"}}`
	const readback = "三者、司机和乘客的医保外用药都按共享保额。"
	setup := func() *Engine {
		e := comparisonChoiceEngine()
		opts := e.tools.quoteBrief.Plans["motor"].Options
		opts[driverMedical], opts[passengerMedical] = []string{"共享保额"}, []string{"共享保额"}
		return e
	}
	t.Run("after cut comparison", func(t *testing.T) {
		e := setup()
		e.tools.lastResult.Request.Arguments = json.RawMessage(twoLimitArgs)
		e.tools.lastResultCut = true
		hear := func(text string) { e.requestedLiability.hear(text, e.liabilityOptions()) }
		hear("比较三者险三百万和四百万。")
		hear("你叫什么名字？")
		const choice = "小翠儿，我选三百万那档。"
		hear(choice)
		before, version := e.memorySnapshot()
		if got := e.quotePromptReply(stagePromptTest(t, e, choice, twoLimitArgs)); got != "三者险按300万，还有其他保障要调整吗？" {
			t.Fatalf("choice readback: %q", got)
		}
		hear("医保外，用药怎么选？")
		hear(request)
		p := stagePromptTest(t, e, request, riders)
		if got := e.quotePromptReply(p); got != "三者险按300万，"+readback+"其他保障还需要改吗？" {
			t.Fatalf("readback: %q, stage: %s", got, p.outputs["stage"])
		}
		if after, v := e.memorySnapshot(); v != version || string(after) != string(before) || e.tools.confirmedRevision != "" {
			t.Fatal("readback committed a revision without approval")
		}
	})
	t.Run("only staged additions", func(t *testing.T) {
		e := setup()
		p := stagePromptTest(t, e, "三项都按共享保额，加上。", riders)
		if got := e.quotePromptReply(p); got != readback+"还有其他保障要调整吗？" {
			t.Fatalf("read back unstaged coverage: %q", got)
		}
		p.turn.Transcript = "这三类都按共享保额加上。"
		if got := e.quotePromptReply(p); got != readback+"还有其他保障要调整吗？" {
			t.Fatalf("unexpected readback: %q", got)
		}
		for _, text := range []string{"这三项不要按共享保额加上。", "这三项都按共享保额加上？", "三项都按共享保额加上，免赔额是什么意思？"} {
			p.turn.Transcript = text
			if got := e.quotePromptReply(p); got != "" {
				t.Errorf("unexpected automatic readback for %q: %s", text, got)
			}
		}
		p.turn.Transcript = request
		delete(e.tools.quoteBrief.Plans["motor"].Options, driverMedical)
		if got := e.quotePromptReply(p); got != "" {
			t.Fatalf("read back unavailable coverage: %q", got)
		}
	})
}

func TestQuotePromptChoiceAndNameKeepsModelAnswer(t *testing.T) {
	const text = "那选三百万那一档，对了，你叫什么名字？"
	const reply = "我叫小林。三者险按300万，还有其他保障要调整吗？"
	opts := quoteConfig()
	c := newCollector(opts.Cfg.ClientRate)
	q := &blockedRevisionQuote{requests: make(chan tools.Request, 1)}
	e := startQuoteEngine(t, opts, Deps{ASR: newTrailingASR("x"), LLM: &oneDeltaLLM{text: reply}, Emit: c.emit}, q)
	e.SeedMemory(map[string]any{"quote": map[string]any{"三者险": "200万"}})
	receipt := make(chan string, 1)
	e.post(func() {
		tool := e.tools.byName["quote_total"]
		tool.Speech = &tools.QuoteSpeech{ConfirmRevisions: true}
		e.tools.byName[tool.Name] = tool
		e.tools.quoteBrief = comparisonChoiceEngine().tools.quoteBrief
		e.tools.lastResult = &tools.Task{Tool: tool, Request: tools.Request{Arguments: json.RawMessage(twoLimitArgs)}, Result: tools.Result{Output: json.RawMessage(`{"status":"quote"}`)}}
		e.requestedLiability.hear("比较三者险三百万和四百万。", e.liabilityOptions())
		e.requestedLiability.hear(text, e.liabilityOptions())
		turn := e.tracker.Begin(text, false)
		e.commitTurn(turn)
		call := revisionCall(twoLimitArgs)
		call.ID = "choice"
		out, _, _ := e.submitTask(backendJob{turn: turn}, call, e.confirmationTool(tool, call))
		receipt <- out
		e.startContinuation(&pendingResponse{delegationID: "choice", createdAt: time.Now(), turn: turn, calls: []provider.ToolCall{call}, outputs: map[string]string{call.ID: out}})
	})
	if out := <-receipt; !strings.Contains(out, quoteRevisionSaved) || !strings.Contains(out, "名字") || !strings.Contains(out, `"三者险":"300万"`) {
		t.Fatalf("lost question or selection: %s", out)
	}
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end) && !strings.Contains(c.allOutput(), "？"); {
		time.Sleep(10 * time.Millisecond)
	}
	if got := c.allOutput(); got != reply {
		t.Fatalf("name answer replaced by readback: %q", got)
	}
	if len(q.requests) > 0 {
		t.Fatal("started pricing before caller approval")
	}
}

func TestReadBackOnlyTheStagedSharedRider(t *testing.T) {
	e := comparisonChoiceEngine()
	p := stagePromptTest(t, e, "医保外用药，我想按共享保额加上。", `{"config":{"医保外用药责任险-三者":"共享保额"}}`)
	if got := e.quotePromptReply(p); got != "三者的医保外用药按共享保额。还有其他保障要调整吗？" {
		t.Fatalf("wrong scope %q", got)
	}
	p2 := stagePromptTest(t, comparisonChoiceEngine(), "医保外用药，我想按共享保额加上。", `{"config":{"医保外用药责任险-三者":"共享保额","三者险":"300万"}}`)
	if got := e.quotePromptReply(p2); got != "" {
		t.Fatalf("accepted a different revision: %q", got)
	}
	combined := comparisonChoiceEngine()
	p2 = stagePromptTest(t, combined, "医保外用药，我想按共享保额加上。", `{"config":{"医保外用药责任险-三者":"共享保额","三者险":"300万"}}`)
	if got := combined.quotePromptReply(p2); !strings.HasPrefix(got, "三者险按300万，三者的医保外用药按共享保额。") {
		t.Fatalf("lost staged limit: %q", got)
	}
	for _, text := range []string{"三类医保外都按共享保额加上。", "医保外用药，我想按共享保额加上，多少钱？", "医保外用药，我想按共享保额加上，司机也要。"} {
		p.turn.Transcript = text
		if got := e.quotePromptReply(p); got != "" {
			t.Fatalf("lost context %q: %q", text, got)
		}
	}
}
