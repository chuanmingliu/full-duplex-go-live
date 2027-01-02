package duplex

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/chuanmingliu/golive/internal/provider/mock"
)

// The caller's questions deliberately have no connection to insurance. Only
// the quote callback can supply the price. A misbehaving continuation tries
// to submit a second quote despite the absence of a tool schema.
type obligationModel struct{}

func (obligationModel) Name() string { return "obligation-fixture" }

func (obligationModel) Stream(_ context.Context, req provider.LLMRequest) (<-chan provider.LLMDelta, error) {
	out := make(chan provider.LLMDelta, 4)
	last := req.Messages[len(req.Messages)-1].Content
	var reply string
	switch {
	case strings.Contains(last, "3200"):
		reply = "本次报价三千二百元。"
	case len(req.Tools) != 0:
		reply = "不能放进微波炉。"
	default:
		out <- provider.LLMDelta{ToolCall: &provider.ToolCall{ID: "duplicate", Name: "quote_total", Arguments: "{}"}}
		var points []resumeClause
		if err := json.Unmarshal([]byte(strings.TrimPrefix(last, recoveryPrefix)), &points); err == nil && len(points) > 0 {
			parts := make(map[string]string)
			for _, point := range points {
				parts[point.ID] = obligationAnswer(point.Request)
			}
			// Split inside the first clause and before the closing brace.
			// The player should never see the transport punctuation.
			raw, _ := json.Marshal(parts)
			runes := []rune(string(raw))
			out <- provider.LLMDelta{Text: string(runes[:4])}
			out <- provider.LLMDelta{Text: string(runes[4 : len(runes)-1])}
			reply = "}"
		} else {
			reply = obligationAnswer(last)
		}
	}
	out <- provider.LLMDelta{Text: reply}
	close(out)
	return out, nil
}

func obligationAnswer(question string) string {
	switch {
	case strings.Contains(question, "什么是传导"):
		return "传导是热量通过接触传递，"
	case strings.Contains(question, "什么是真空"):
		return "真空里的气体很少。"
	case strings.Contains(question, "保温杯"):
		return "杯盖减少散热。"
	default:
		return "未知问题。"
	}
}

func TestObligationsNestedCutsBeforeQuote(t *testing.T) {
	opts := quoteConfig()
	opts.Cfg.Duplex.InterruptionRecovery = true
	opts.Cfg.Duplex.PhraseCache = false
	opts.Cfg.Duplex.PlaybackPaced = false
	opts.ClientRate = opts.Cfg.ClientRate
	c := newCollector(opts.ClientRate)
	model := &recordingLLM{inner: obligationModel{}}
	e := New(opts, Deps{LLM: model, TTS: &mock.TTS{MSPerRune: 3, ChunkMS: 20}, Emit: c.emit})
	defer e.Close()
	e.ctx = context.Background()
	quote := &slowQuote{}
	e.toolExec = quote
	e.setupTools()
	e.wg.Add(1)
	go func() { defer e.wg.Done(); e.player.Run(&e.gen) }()

	// Drive recognizer commits on the loop thread, leaving the real task
	// completion posted until all three cuts have happened.
	ask := func(text string) *Turn {
		turn := e.beginCallerTurn(text, false)
		e.commitTurn(turn)
		return turn
	}
	origin := ask("先算一下保费。")
	_, id, _ := e.submitTask(backendJob{turn: origin}, provider.ToolCall{
		ID: "first", Name: "quote_total", Arguments: "{}",
	}, e.tools.byName["quote_total"])
	if id == "" {
		t.Fatal("quote did not start")
	}
	e.userOpen = true
	for _, step := range []struct{ question, draft string }{
		{"保温杯为什么能保温？", "杯壁有真空夹层，杯盖也能减少散热。"},
		{"什么是真空？", "真空里的气体很少，能减少传导。"},
		{"什么是传导？", "传导是热量通过接触传递。"},
	} {
		turn := ask(step.question)
		turn.AppendResponse(step.draft)
		e.captureInterruption()
	}
	latest := ask("能放进微波炉吗？")
	waitFor(t, "ready price while caller still speaking", time.Second, func() bool {
		e.runPosted()
		return len(e.tools.deliveries) == 1
	})
	// The VAD can close between clauses while the simulator still owns
	// the floor. Neither a wake nor repeated ticks may take it away.
	e.userOpen = false
	path := t.TempDir() + "/sim-test"
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	e.simFloor.path.Store(&path)
	for i := 0; i < 20; i++ {
		e.maybeDeliver()
		e.drainDeferred()
	}
	if len(model.requests()) != 0 || e.tracker.Current() != latest || e.tools.delivered != 0 {
		t.Fatal("resumption or callback took the floor while the caller was still speaking")
	}
	e.simFloor.path.Store(nil)
	e.startBackend(latest, "final_transcript")
	waitFor(t, "unwind and single callback", 4*time.Second, func() bool {
		e.runPosted()
		e.maybeDeliver()
		e.drainDeferred()
		return e.tools.delivered == 1 && !e.assistantHasFloor() && strings.Contains(c.allOutput(), "三千二百元")
	})
	e.runPosted()
	e.maybeDeliver()
	want := "不能放进微波炉。传导是热量通过接触传递，真空里的气体很少。杯盖减少散热。本次报价三千二百元。"
	if got := c.allOutput(); got != want {
		t.Fatalf("played %q, want %q", got, want)
	}
	if quote.runs.Load() != 1 || e.tools.delivered != 1 || e.obligations.pending() || len(c.errorCodes()) != 0 {
		t.Fatalf("quotes=%d deliveries=%d pending=%v errors=%v", quote.runs.Load(), e.tools.delivered, e.obligations.pending(), c.errorCodes())
	}
	requests := model.requests()
	if len(requests) != 3 {
		t.Fatalf("got %d model requests, want latest answer, one combined recovery and price", len(requests))
	}
	req := requests[1]
	if len(req.Tools) != 0 || req.ToolChoice != nil || req.ParallelToolCalls != nil {
		t.Fatal("continuation was allowed to execute tools")
	}
	last := req.Messages[len(req.Messages)-1]
	raw, ok := strings.CutPrefix(last.Content, recoveryPrefix)
	var points []resumeClause
	if last.Role != provider.RoleUser || !ok || json.Unmarshal([]byte(raw), &points) != nil || len(points) != 3 {
		t.Fatalf("missing combined playback checkpoints: %q", last.Content)
	}
	for i, question := range []string{"什么是传导？", "什么是真空？", "保温杯为什么能保温？"} {
		if points[i].Request != question {
			t.Fatalf("checkpoint %d has %q, want %q", i, points[i].Request, question)
		}
	}
}

func TestObligationsRepeatedInterruptionsAndCancellation(t *testing.T) {
	e, _, _, _ := newAckHandoffTest(t)
	e.opts.Delegation = live.DelegationResponses
	e.opts.Cfg.Duplex.InterruptionRecovery = true
	e.deps.LLM = mock.NewLLM()
	e.userOpen = true
	turn := e.beginCallerTurn("What is a vacuum?", false)
	e.commitTurn(turn)
	turn.AppendResponse("There are very few molecules.")
	e.captureInterruption()
	guess := e.beginCallerTurn("Forget that.", true)
	e.bindInterruption(guess)
	if e.obligations.pending() || e.pendingInterruption == nil {
		t.Fatal("a partial transcript consumed the checkpoint")
	}
	e.commitTurn(e.beginCallerTurn("What is a molecule?", false))
	if !e.obligations.pending() {
		t.Fatal("confirmed follow-up lost the original request")
	}
	guess = e.beginCallerTurn("Forget that.", true)
	e.bindInterruption(guess)
	if !e.obligations.pending() {
		t.Fatal("speculation cancelled a pending answer")
	}
	e.commitTurn(e.beginCallerTurn("What is a vacuum?", false))
	if e.obligations.pending() {
		t.Fatal("repeating the same question left a duplicate answer to replay")
	}
	e.tracker.Current().AppendResponse("A vacuum means almost no matter.")
	e.captureInterruption()
	e.commitTurn(e.beginCallerTurn("什么是分子？", false))
	e.tracker.Current().AppendResponse("分子是")
	e.captureInterruption()
	e.commitTurn(e.beginCallerTurn("不用再解释了。", false))
	if e.obligations.pending() || e.pendingInterruption != nil {
		t.Fatal("explicit cancellation left an interrupted answer live")
	}
}

// A caller can cut off a continuation itself, including before its first
// synthesized word. Keep one copy and require the replacement's own receipt.
func TestObligationsCutDuringResume(t *testing.T) {
	e, _, _, _ := newAckHandoffTest(t)
	e.opts.Delegation = live.DelegationResponses
	e.opts.Cfg.Duplex.InterruptionRecovery = true
	e.deps.LLM = mock.NewLLM()
	e.enqueueSpeech(live.InterruptionContext{
		ItemID: "original", Request: "Explain the route.", Completed: "Go north.", Draft: "Turn left.",
	})
	// Assign the same owner metadata as a resumption without starting
	// synthesis, so the order of player receipts is under test control.
	attempt := func() (*Turn, PlaybackReport) {
		o := e.obligations.stack[0]
		cp := o.checkpoint
		turn := e.tracker.Begin("", false)
		turn.resumePoint, turn.originRequest = &cp, cp.Request
		o.owner = turn
		e.commitTurn(turn)
		return turn, PlaybackReport{owner: turn, TurnID: turn.ID, Generation: turn.Generation,
			Revision: turn.Revision, TotalMS: 900, PlayedMS: 900, SpokenText: "Turn left."}
	}
	first, cut := attempt()
	first.AppendResponse("Turn left at the bridge.")
	e.captureInterruption()
	cut.PlayedMS, cut.SpokenText = 180, "Turn"
	e.completePlayback(&playbackCompletion{report: cut, truncated: true}, false)
	if !e.obligations.pending() {
		t.Fatal("truncated playback retired the answer")
	}
	e.commitTurn(e.beginCallerTurn("Which bridge?", false))
	if got := e.obligations.stack; len(got) != 1 || got[0].checkpoint.Completed != "Go north." || got[0].checkpoint.Draft != "Turn left at the bridge." {
		t.Fatalf("retry lost its playback boundary or created a duplicate: %+v", got)
	}
	_, stale := attempt()
	e.captureInterruption() // caller spoke again before the first model token
	e.commitTurn(e.beginCallerTurn("And after that?", false))
	if got := e.obligations.stack; len(got) != 1 || got[0].checkpoint.Draft != "Turn left at the bridge." {
		t.Fatal("cut during inference discarded the earlier draft")
	}
	_, filler := attempt()
	filler.SpokenText = "稍等一下。"
	e.completePlayback(&playbackCompletion{report: filler}, false)
	if !e.obligations.pending() {
		t.Fatal("a holding phrase counted as an answer")
	}
	_, current := attempt()
	wrong := current
	wrong.Revision++
	e.completePlayback(&playbackCompletion{report: stale}, false)
	e.completePlayback(&playbackCompletion{report: wrong}, false)
	if !e.obligations.pending() {
		t.Fatal("late or wrong-revision playback cleared the replacement")
	}
	e.completePlayback(&playbackCompletion{report: current}, false)
	if e.obligations.pending() {
		t.Fatal("matching natural completion did not retire the answer")
	}
}

// A new caller turn can arrive before the first token of every answer.
func TestObligationsContinuousBurstBeforeSpeech(t *testing.T) {
	e, _, _, _ := newAckHandoffTest(t)
	e.opts.Delegation = live.DelegationResponses
	e.opts.Cfg.Duplex.InterruptionRecovery = true
	e.deps.LLM = mock.NewLLM()
	e.userOpen = true
	for i := 0; i < 32; i++ {
		question := fmt.Sprintf("What is item %d", i)
		if i == 0 {
			question = "保额是什么"
		}
		e.commitTurn(e.beginCallerTurn(question, false))
		e.captureInterruption()
		if e.pendingInterruption == nil || e.pendingInterruption.Request != question {
			t.Fatalf("lost unpunctuated request %q", question)
		}
		if len(e.obligations.stack) > maxObligations || (i > 0 && !e.drainObligations()) {
			t.Fatal("unbounded queue or interrupted caller")
		}
	}
	q := &e.obligations
	if len(q.stack) != maxObligations || q.stack[0].checkpoint.Request != "保额是什么" || q.next().checkpoint.Request != "What is item 30" {
		t.Fatalf("wrong burst retention: first=%q, latest=%q", q.stack[0].checkpoint.Request, q.next().checkpoint.Request)
	}
	e.commitTurn(e.beginCallerTurn("Forget it", false))
	if q.pending() || e.pendingInterruption != nil {
		t.Fatal("cancel did not clear the entire burst")
	}
}

func TestObligationsMergedRequest(t *testing.T) {
	for _, tc := range []struct {
		text string
		want bool
	}{
		{"帮我按，三者三百万，算一下保费，顺便讲讲车损险，和三者险的区别？", true},
		{"按三者两百万报价，解释一下传导和对流的区别", true},
		{"按三者两百万报价，讲讲改成三百万的区别", false},
		{"按三者两百万报价，先别算，说说传导和对流的区别", false},
	} {
		tier, question := quoteAndQuestion(tc.text)
		if question != tc.want || (tier != "") != tc.want {
			t.Fatalf("merged request %q: got %q, %v", tc.text, tier, question)
		}
	}
}

func TestObligationsEmptyFinalDuringResumption(t *testing.T) {
	cfg := testConfig()
	cfg.Duplex.InterruptionRecovery = true
	cfg.Duplex.PhraseCache = false
	cfg.Duplex.PlaybackPaced = false
	c := newCollector(cfg.ClientRate)
	e := New(Options{Cfg: cfg, ClientRate: cfg.ClientRate}, Deps{
		LLM: obligationModel{}, TTS: &mock.TTS{MSPerRune: 3, ChunkMS: 20}, Emit: c.emit,
	})
	defer e.Close()
	e.ctx = context.Background()
	e.enqueueSpeech(live.InterruptionContext{ItemID: "original", Request: "保温杯为什么能保温", Completed: "内壁隔热。"})
	o := e.obligations.next()
	owner := e.tracker.Begin("", false)
	owner.originRequest = o.checkpoint.Request
	o.owner = owner
	e.commitTurn(owner)
	e.pendingInterruption = &live.InterruptionContext{
		ItemID: owner.ID, Revision: owner.Revision, Request: owner.originalRequest(), Completed: "夹层是真空。", Segment: "还有杯盖。",
	}
	e.gen.Bump()
	e.wg.Add(1)
	go func() { defer e.wg.Done(); e.player.Run(&e.gen) }()
	if !e.drainObligations() || e.pendingInterruption != nil || o.owner == owner || o.checkpoint.Completed != "内壁隔热。夹层是真空。" {
		t.Fatal("empty recognition left a stale checkpoint or lost the new playback boundary")
	}
	waitFor(t, "retry after silence", time.Second, func() bool {
		e.runPosted()
		return !e.obligations.pending()
	})
	e.commitTurn(e.beginCallerTurn("几点了？", false))
	if e.obligations.pending() || c.allOutput() != "杯盖减少散热。" {
		t.Fatalf("retried a completed answer after silence: %q", c.allOutput())
	}
}

func TestObligationsSingleQuestionAcrossFinals(t *testing.T) {
	for _, tc := range []struct {
		first, next, heard string
		want               bool
	}{
		{"明白了。", "等一下。", "", false},
		{"次数多了。", "会不会？", "", false},
		{"这样申请。", "可不可以？", "", false},
		{"这样申请。", "可不可以？", "先提交材料。", true},
		{"为什么会这样", "会不会？", "", true},
		{"次数多了。", "那另一个呢？", "", true},
	} {
		t.Run(tc.first+tc.next, func(t *testing.T) {
			e, _, _, _ := newAckHandoffTest(t)
			e.opts.Delegation = live.DelegationResponses
			e.opts.Cfg.Duplex.InterruptionRecovery = true
			e.deps.LLM = mock.NewLLM()
			e.enqueueSpeech(live.InterruptionContext{ItemID: "earlier", Request: "Explain gravity."})
			e.pendingInterruption = &live.InterruptionContext{ItemID: "cut", Request: tc.first, Completed: tc.heard, Segment: "刚才说到这里。"}
			next := e.beginCallerTurn(tc.next, false)
			e.commitTurn(next)
			if !next.separateRecovery || e.pendingInterruption != nil || (len(e.obligations.stack) == 2) != tc.want || e.obligations.stack[0].checkpoint.ItemID != "earlier" {
				t.Fatalf("wrong queue after %q then %q: %+v", tc.first, tc.next, e.obligations.stack)
			}
		})
	}
}

func TestObligationsPlaybackBoundaryOverridesEstimatedHistory(t *testing.T) {
	cp := &live.InterruptionContext{Request: "Compare conduction and convection.", Completed: "I will check. ", Segment: "Conduction transfers heat by contact. Convection involves bulk motion."}
	history := []provider.Message{
		{Role: provider.RoleUser, Content: cp.Request},
		{Role: provider.RoleAssistant, Content: "I will check. Conduction transfers heat by contact. Convection"},
		{Role: provider.RoleUser, Content: "What is heat?"},
		{Role: provider.RoleAssistant, Content: "Heat is energy in transit."},
	}
	req := resumeRequest(provider.LLMRequest{Messages: history}, cp)
	if req.Messages[1].Content != cp.Completed || req.Messages[3].Content != history[3].Content || !strings.Contains(req.Messages[len(req.Messages)-1].Content, cp.Segment) {
		t.Fatal("unheard draft presented as completed speech, or missing from checkpoint")
	}
	if !strings.Contains(history[1].Content, "Conduction") {
		t.Fatal("private resumption changed stored history")
	}
	cp.Completed = ""
	cp.Segment = "I will check. Conduction transfers heat by contact. Convection involves bulk motion."
	if got := resumeHistory(history, cp); len(got) != 3 || got[1].Content != "What is heat?" {
		t.Fatal("history still asserted playback of a cut first segment")
	}
	cp.Segment = "An unrelated text."
	if got := resumeHistory(history, cp); len(got) != 4 || got[1].Content != history[1].Content {
		t.Fatal("unrelated historical speech was removed")
	}
}
