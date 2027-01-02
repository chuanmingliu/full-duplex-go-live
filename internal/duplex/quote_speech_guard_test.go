package duplex

import (
	"strings"
	"testing"

	"github.com/chuanmingliu/golive/internal/tools"
)

func g39QuoteInFlight(t *testing.T) (*Engine, *tools.Task, *Turn) {
	t.Helper()
	e, _, _, seed := newAckHandoffTest(t)
	e.opts.Cfg.Duplex.QuoteInterruptionRecovery = true
	e.tools = confirmationEngine().tools
	ts := e.tools
	ts.lastResult.ID = "older"
	ts.lastResult.Result.Output = []byte(`{"status":"quote","currency":"CNY","total":4200,"lines":[{"coverage":"车损险","choice":"8万","premium":3750}]}`)
	ts.lastResultComplete = true
	memory, version := e.memorySnapshot()
	task := &tools.Task{ID: "current", Tool: ts.byName["quote_total"], Request: tools.Request{Memory: memory, MemoryVersion: version, Arguments: []byte(`{"config":{"车损险":true}}`)}}
	ts.latest = map[string]string{"quote_total": task.ID}
	ts.tasks = map[string]*tools.Task{task.ID: task}
	ts.recent = map[string]recentCall{"quote_total": {id: task.ID}}
	ts.quoteTaskID = task.ID
	// Completion queues the new result behind a user who still has the floor.
	e.userOpen = true
	seed.turn.Transcript = "那车损险的保额是多少？"
	return e, task, seed.turn
}

const g39QuoteData = `{"status":"quote","currency":"CNY","total":6721.45,"lines":[{"coverage":"车损险","choice":"83万","premium":4000},{"coverage":"三者险","choice":"200万","premium":2721.45}]}`

func TestG39QuoteSpeechFollowsCompletion(t *testing.T) {
	e, task, turn := g39QuoteInFlight(t)
	if text := e.memoryBlock(); strings.Contains(text, "4200") {
		t.Fatal("previous quote presented as active:", text)
	}
	guard := e.newQuoteSpeechGuard(turn)
	if guard == nil || guard.wait == nil {
		t.Fatal("no task bound")
	}
	if text := guard.push("三种方案的价格还在", false); text != "" {
		t.Fatal(text)
	}
	task.Result.Output = []byte(g39QuoteData)
	e.onTaskDone(task)
	if got := guard.push("计算。", true); !strings.Contains(got, "到了") || strings.Contains(got, "计算") {
		t.Fatalf("stale status %q", got)
	}
	if ts := e.tools; ts.lastResult.ID != "older" || len(ts.deliveries) != 1 {
		t.Fatal("callback ownership changed")
	}
	if text := e.memoryBlock(); strings.Contains(text, "4200") || !strings.Contains(text, "6721.45") {
		t.Fatal(text)
	}
	if reply := e.directQuoteReply(turn); reply != "车损险的保额是83万。" {
		t.Fatalf("used wrong limit %q", reply)
	}
	for _, bad := range []string{"总保费四千二百元。", "总保费是4200元。", "总价是４２００元。"} {
		g := e.newQuoteSpeechGuard(turn)
		var speech strings.Builder
		for _, r := range bad {
			speech.WriteString(g.push(string(r), false))
		}
		speech.WriteString(g.push("", true))
		if got := speech.String(); !strings.Contains(got, "到了") || strings.ContainsAny(got, "元块") {
			t.Fatalf("leaked old premium %q", got)
		}
	}
	g := e.newQuoteSpeechGuard(turn)
	if got := g.push("车损险的保额是八万，", false); got != "车损险的保额是83万，" {
		t.Fatalf("stale choice %q", got)
	}
	if got := g.push("举例说，假设维修费用是4200元。", true); got != "举例说，假设维修费用是4200元。" {
		t.Fatalf("altered independent example: %q", got)
	}
	if len(e.tools.deliveries) != 1 || e.tools.delivered != 0 {
		t.Fatal("stole callback")
	}
}

func TestG39QuoteSpeechCurrentFactsOnly(t *testing.T) {
	for _, mode := range []string{"stale-memory", "fresh", "comparison", "displaced", "failed", "duplicate", "cancelled", "draft", "pending"} {
		t.Run(mode, func(t *testing.T) {
			e, task, turn := g39QuoteInFlight(t)
			if mode == "pending" {
				if got := e.newQuoteSpeechGuard(turn).push("报价结果出来了。", true); !strings.Contains(got, "核算") {
					t.Fatalf("announced result while running: %s", got)
				}
				return
			}
			task.Result.Output = []byte(g39QuoteData)
			switch mode {
			case "failed":
				task.Result.Output = []byte(`{"status":"error"}`)
			case "comparison":
				task.Request.Arguments = []byte(`{"configs":[{"三者险":"100万"},{"三者险":"200万"}]}`)
			case "duplicate":
				task.Result.Output = []byte(strings.Replace(g39QuoteData, "三者险", "车损险", 1))
			}
			e.onTaskDone(task)
			switch mode {
			case "stale-memory":
				e.tools.memory.Patch([]byte(`{"vehicle":{"value":50000}}`))
			case "displaced":
				e.tools.quoteTaskID = "new"
			case "cancelled":
				task.Cancel()
			case "draft":
				e.tools.quoteRevision = &pendingQuoteRevision{ID: "future"}
			case "fresh":
				e.tools.lastResult = task
				e.tools.lastResultComplete = true
				e.tools.deliveries = nil
				g := e.newQuoteSpeechGuard(turn)
				if got := g.push("本次总价是四千二百元。", true); got != "本次总价是6721.45元。" {
					t.Fatalf("wrong price %q", got)
				}
				return
			}
			if got := e.quotedLimitReply(turn.Transcript); got != "" {
				t.Fatalf("unvalidated direct limit %q", got)
			}
		})
	}
}

func TestG39QuoteProposalCannotSpeakWrongTier(t *testing.T) {
	e, _, turn := g39QuoteInFlight(t)
	turn.Transcript = "三者险如果改成三百万。"
	g := e.newQuoteSpeechGuard(turn)
	got := g.push("三者险改成四", false) + g.push("百万，还有其他保障要调整吗？", true)
	if got != "三者险改成300万，还有其他保障要调整吗？" {
		t.Fatal(got)
	}
	if e.tools.quoteRevision != nil || e.tools.confirmedRevision != "" {
		t.Fatal("speech changed pricing state")
	}
}
func TestG39QuoteUnrelatedSpeechStreamsImmediately(t *testing.T) {
	e, task, turn := g39QuoteInFlight(t)
	task.Result.Output = []byte(g39QuoteData)
	e.onTaskDone(task)
	for _, text := range []string{"交强险必须买", "定损就是确定修理需要多少钱", "正在计算赔付金额。", "一共200元的停车费。", "一共3。", "去年4200元。", "如果车损险的保额是十万，"} {
		g := e.newQuoteSpeechGuard(turn)
		if got := g.push(text, false); got != text {
			t.Errorf("altered unrelated text %q => %q", text, got)
		}
	}
	for _, text := range []string{"加上免赔额之后总保费四千二百元。", "去年4200元,现在总价4200元。"} {
		g := e.newQuoteSpeechGuard(turn)
		got := g.push(text, true)
		if !strings.Contains(got, "到了") || strings.Contains(got, "四千二百") || strings.Contains(got, "总价4200") {
			t.Fatal(got)
		}
	}
}
