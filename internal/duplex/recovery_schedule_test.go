package duplex

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/chuanmingliu/golive/internal/provider/mock"
	"github.com/chuanmingliu/golive/internal/tools"
)

func TestRecoveryScheduleCurrentFunctionResult(t *testing.T) {
	for _, tc := range []struct {
		name  string
		async bool
	}{
		{"immediate tool output", false},
		{"deferred task acknowledgment", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, p := newLateContinuationTest(t)
			e.ensureUserRecorded(p.turn)
			p.calls[0].Name = "lookup"
			e.opts.Cfg.Duplex.InterruptionRecovery = true
			e.enqueueSpeech(live.InterruptionContext{ItemID: "old", Request: "杯盖为什么能保温？", Segment: "杯盖减少蒸发。"})
			if tc.async {
				p.generatedAck = true
				p.scriptedTask = "background"
			}
			e.continuations = append(e.continuations, p)
			e.userOpen = true
			e.drainDeferred()
			if e.tracker.Current() != p.turn {
				t.Fatal("took floor from caller")
			}
			e.userOpen = false
			e.drainDeferred()
			cur := e.tracker.Current()
			if !e.obligations.pending() {
				t.Fatal("independent explanation lost")
			}
			if tc.async {
				if cur.resumePoint == nil || len(e.continuations) != 1 {
					t.Fatal("deferred acknowledgment overtook question")
				}
			} else if cur.resumePoint != nil || len(e.continuations) != 0 || cur.originalRequest() != p.turn.Transcript || toolOutputsInHistory(e)["m1"] != 1 {
				t.Fatalf("resume=%v continuations=%d origin=%q expected=%q recorded=%v", cur.resumePoint, len(e.continuations), cur.originalRequest(), p.turn.Transcript, toolOutputsInHistory(e))
			}
		})
	}
}

func TestRecoveryScheduleInterruptedPlanEdit(t *testing.T) {
	opts := quoteConfig()
	opts.Cfg.Duplex.InterruptionRecovery = true
	opts.Cfg.Duplex.QuoteInterruptionRecovery = true
	opts.Cfg.Duplex.PhraseCache = false
	opts.Cfg.Duplex.PlaybackPaced = false
	opts.ClientRate = opts.Cfg.ClientRate
	c := newCollector(opts.ClientRate)
	model := &recordingLLM{inner: mock.NewLLM()}
	e := New(opts, Deps{LLM: model, TTS: &mock.TTS{MSPerRune: 3, ChunkMS: 20}, Emit: c.emit})
	defer e.Close()
	e.ctx = context.Background()
	e.toolExec = &slowQuote{}
	e.setupTools()
	tool := e.tools.byName["quote_total"]
	tool.Speech = &tools.QuoteSpeech{ConfirmRevisions: true}
	e.tools.byName[tool.Name] = tool
	e.tools.quotedSelection = true
	e.tools.memory = tools.NewMemory(map[string]any{"quote": map[string]any{"三者险": "300万"}})
	e.tools.quoteBrief = comparisonChoiceEngine().tools.quoteBrief
	catalog := e.tools.quoteBrief.Plans["motor"].Options
	catalog[driverMedical], catalog[passengerMedical] = []string{"共享保额"}, []string{"共享保额"}
	before, v := e.memorySnapshot()
	e.wg.Add(1)
	go func() { defer e.wg.Done(); e.player.Run(&e.gen) }()
	edit := e.beginCallerTurn("三项，都按共享保额加上。", false)
	e.commitTurn(edit)
	e.ensureUserRecorded(edit)
	edit.AppendResponse("三项医保外用药都按共享保额加上。")
	e.captureInterruption()
	current := e.beginCallerTurn("然后重新报个总价。", false)
	e.commitTurn(current)
	if !e.obligations.pending() {
		t.Fatal("test must start with interrupted request still pending")
	}
	call := revisionCall(`{"config":{"医保外用药责任险-三者":"共享保额","医保外用药责任险-司机":"共享保额","医保外用药责任险-乘客":"共享保额"}}`)
	call.ID = "staged"
	e.onServerCalls(backendJob{turn: current}, []provider.ToolCall{call})
	if e.obligations.pending() || len(e.continuations) != 0 || e.tracker.Current().resumePoint != nil || e.tracker.Current().originRequest != current.Transcript {
		t.Fatalf("wrong continuation pending=%v queue=%d origin=%q", e.obligations.pending(), len(e.continuations), e.tracker.Current().originRequest)
	}
	waitFor(t, "confirmation readback", 2*time.Second, func() bool { e.runPosted(); e.drainDeferred(); return c.allOutput() != "" && !e.assistantHasFloor() })
	e.runPosted()
	if got := c.allOutput(); strings.Count(got, "共享保额") != 1 || !strings.Contains(got, "调整") || strings.Contains(got, "独立保额") || len(model.requests()) != 0 {
		t.Fatalf("expected one staged confirmation, got %q, generations=%d", got, len(model.requests()))
	}
	if after, w := e.memorySnapshot(); string(before) != string(after) || w != v || len(e.tools.tasks) != 0 || e.tools.quoteRevision == nil || e.tools.quoteRevision.TurnID != current.ID {
		t.Fatal("staging changed consent or submitted the quote")
	}
}

func TestRecoveryScheduleStagedEditReceiptScope(t *testing.T) {
	for _, tc := range []struct {
		name, request string
		alter         func(*pendingResponse)
		wantRetired   bool
	}{
		{"matching edit", "三者险改成四百万。", nil, true},
		{"independent definition", "三者险改成四百万，顺便解释什么是免赔额。", nil, false},
		{"incorrect tier", "三者险改成三百万。", nil, false},
		{"wrong receipt", "三者险改成四百万。", func(p *pendingResponse) { p.outputs["stage"] = `{"status":"awaiting_confirmation"}` }, false},
		{"older checkpoint", "三者险改成四百万。", func(p *pendingResponse) { p.turn.interruption.Revision++ }, false},
		{"not a reprice", "三者险改成四百万。", func(p *pendingResponse) { p.turn.Transcript = "那免赔额是什么意思？" }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, p := newLateContinuationTest(t)
			e.tools = comparisonChoiceEngine().tools
			p.turn = e.tracker.Begin("然后重新报个总价。", false)
			e.commitTurn(p.turn)
			cp := &live.InterruptionContext{ItemID: "edit", Revision: 1, Request: tc.request}
			p.turn.interruption = cp
			e.enqueueSpeech(live.InterruptionContext{ItemID: "other", Request: "为什么杯盖能保温？"})
			e.enqueueSpeech(*cp)
			call := revisionCall(`{"config":{"三者险":"400万"}}`)
			call.ID = "stage"
			p.calls = []provider.ToolCall{call}
			_, out := e.prepareQuoteRevision(p.turn, call)
			p.outputs = map[string]string{call.ID: out}
			if tc.alter != nil {
				tc.alter(p)
			}
			e.retireCoveredEdit(p)
			if (len(e.obligations.stack) == 1) != tc.wantRetired || e.obligations.stack[0].checkpoint.ItemID != "other" || e.tools.quoteRevision == nil {
				t.Fatalf("wrong scope: remaining=%d, receipt=%q", len(e.obligations.stack), out)
			}
		})
	}
}
