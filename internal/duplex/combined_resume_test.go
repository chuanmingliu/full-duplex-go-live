package duplex

import (
	"strings"
	"testing"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider"
)

func groupedQuestions(t *testing.T) (*Engine, *Turn) {
	t.Helper()
	e, _, _, _ := newAckHandoffTest(t)
	for _, request := range []string{"Explain the lid", "What is a vacuum?", "How does heat move?"} {
		e.enqueueSpeech(live.InterruptionContext{ItemID: request, Request: request, Draft: "unspoken " + request})
	}
	turn := e.tracker.Begin("", false)
	e.obligations.bindResume(turn, e.obligations.next())
	if turn.combined == nil {
		t.Fatal("did not combine the outstanding questions")
	}
	e.commitTurn(turn)
	return e, turn
}

func TestCombinedCutKeepsOnlyUnplayedPoints(t *testing.T) {
	e, turn := groupedQuestions(t)
	raw := `{"3":"The lid reduces evaporation.", "2":"a vacuum limits conduction.", "1":"Heat travels by contact,"}`
	if turn.combinedText(raw) != "Heat travels by contact, a vacuum limits conduction. The lid reduces evaporation." {
		t.Fatal("lost clause boundary")
	}
	cp := live.InterruptionContext{ItemID: turn.ID, Revision: turn.Revision, Request: turn.originalRequest(), Completed: "Heat travels by contact,", Segment: "a vacuum limits conduction.", Draft: "The lid reduces evaporation."}
	e.enqueueSpeech(cp)
	q := &e.obligations
	if len(q.stack) != 2 || q.next().checkpoint.Request != "What is a vacuum?" || q.stack[0].checkpoint.Draft != "unspoken Explain the lid" {
		t.Fatal("lost an unfinished point or repeated a completed one")
	}
	next := e.tracker.Begin("", false)
	q.bindResume(next, q.next())
	e.finishObligation(turn, "Heat travels by contact, a vacuum limits conduction. The lid reduces evaporation.")
	if len(q.stack) != 2 || next.combined == nil {
		t.Fatal("stale playback retired newer work")
	}
	played := next.combinedText(`{"1":"A vacuum limits conduction.", "2":"The lid reduces evaporation."}`)
	e.finishObligation(next, played)
	if q.pending() {
		t.Fatal("matching playback did not close both points")
	}
}

func TestCombinedRejectPartialOrInvalidSpeech(t *testing.T) {
	for _, bad := range []string{`{"1":"a","2":"b"`, `{"1":"a","2":"b"}`, `{"1":"a","2":"a","3":"b"}`, `{"1":"a","2":"b","3":"稍等一下。"}`, `{"1":"a","2":"b","4":"c"}`, `{"1":"a","2":"b","3":"这是很长的草稿，这是很长的草稿，这是很长的草稿，这是很长的草稿，这是很长的草稿。"}`, `Here is your reply`} {
		e, turn := groupedQuestions(t)
		if got := turn.combinedText(bad); got != "" {
			t.Fatalf("unexpected output %q", got)
		}
		e.settleCombined(turn, "", false)
		retry := e.tracker.Begin("", false)
		e.obligations.bindResume(retry, e.obligations.next())
		if len(e.obligations.stack) != 3 || retry.combined != nil {
			t.Fatal("failed group did not fall back to individual answers")
		}
	}
}
func TestCombinedShortPlaybackDoesNotConsumeTail(t *testing.T) {
	e, turn := groupedQuestions(t)
	turn.combinedText(`{"1":"热量通过接触传递","2":"真空能减少传导。","3":"杯盖减少蒸发。"}`)
	e.finishObligation(turn, "热量通过接触传递，真空能减少传导。杯盖")
	if len(e.obligations.stack) != 1 || e.obligations.next().checkpoint.Request != "Explain the lid" {
		t.Fatal("speech filter hid a missing tail")
	}
}

func TestCombinedDropsObsoleteStatus(t *testing.T) {
	_, turn := groupedQuestions(t)
	turn.combined.points[0].Completed = "我正在核算，"
	turn.combined.points[0].Segment = "一会儿就出结果。热量通过接触传递。"
	req := turn.combined.request(provider.LLMRequest{Messages: []provider.Message{
		{Role: provider.RoleSystem, Content: "Follow the original rules."},
		{Role: provider.RoleUser, Content: "stale question"},
		{Role: provider.RoleAssistant, Content: "Please wait."},
	}})
	text := req.Messages[len(req.Messages)-1].Content
	if len(req.Messages) != 3 || req.Messages[0].Content != "Follow the original rules." || strings.Contains(text, "正在核算") || strings.Contains(text, "一会儿就出结果") || !strings.Contains(text, "热量通过接触传递") {
		t.Fatalf("wrong context: %+v", req.Messages)
	}
	got := turn.combinedText(`{"1":"热量通过接触传递，","2":"真空能减少传导。","3":"杯盖减少蒸发；费用正在核算。"}`)
	if got != "热量通过接触传递，真空能减少传导。杯盖减少蒸发" {
		t.Fatal(got)
	}
	if got := turn.combinedText(`{"1":"Heat travels by contact,", "2":"A vacuum slows conduction.", "3":"I'm still checking."}`); got != "" {
		t.Fatal(got)
	}
}

func TestCombinedSkipsOnlyOptionalExample(t *testing.T) {
	cp := live.InterruptionContext{Request: "什么是真空？", Completed: "真空就是几乎没有气体的空间，", Segment: "比如两层杯壁之间。"}
	if needsSeparateAnswer(&cp, "还有呢") {
		t.Fatal("repeated an already heard definition")
	}
	for _, question := range []string{"什么是真空？举例说说。", "什么是真空和传导？", "为什么能保温？", "What is conduction? Give an example."} {
		cp.Request = question
		if !needsSeparateAnswer(&cp, "还有呢") {
			t.Fatal(question)
		}
	}
	cp.Request = "What is conduction?"
	cp.Completed = "Conduction is heat transfer through contact. "
	cp.Segment = "For example, a hot pan."
	if needsSeparateAnswer(&cp, "next") {
		t.Fatal("replayed an optional example")
	}
	cp.Completed = ""
	if !needsSeparateAnswer(&cp, "next") {
		t.Fatal("credited an unplayed definition")
	}
}

func TestCombinedSeparatesOperationAndExplanation(t *testing.T) {
	cp := live.InterruptionContext{Request: "帮我查下库存，顺便讲讲两种杯盖的区别。", Completed: "正在查询，", Segment: "稍等一下。一个旋紧，另一个按压。"}
	point := clauseFor(0, cp)
	if point.Request != "讲讲两种杯盖的区别。" || point.Hint != "一个旋紧，另一个按压。" || point.Heard != "" {
		t.Fatalf("%+v", point)
	}
	cp.Request = "解释一下真空，顺便讲讲两种杯盖的区别。"
	if clauseFor(0, cp).Request != cp.Request {
		t.Fatal("lost the first explanation")
	}
	cp.Request = "Check my order and explain vacuum insulation."
	cp.Completed = "I'm checking."
	if clauseFor(0, cp).Request != "explain vacuum insulation." {
		t.Fatal("stale operation")
	}
	if got := stripProgress("金额稍后算，热量通过接触传递。"); got != "热量通过接触传递。" {
		t.Fatal(got)
	}
}

func TestCombinedRetainsSubjectOfEllipsis(t *testing.T) {
	cp := live.InterruptionContext{Request: "那是什么？", Segment: "内壁的真空夹层能减少热传导。"}
	if clauseFor(0, cp).Hint != cp.Segment {
		t.Fatal("lost subject of the interrupted definition")
	}
}

func TestCombinedLastPointStaysBriefAfterAnotherCut(t *testing.T) {
	e, turn := groupedQuestions(t)
	turn.combinedText(`{"1":"Heat travels by contact,", "2":"a vacuum limits conduction.", "3":"The lid reduces evaporation."}`)
	e.settleCombined(turn, "Heat travels by contact, a vacuum limits conduction.", true)
	q := &e.obligations
	next := e.tracker.Begin("", false)
	q.bindResume(next, q.next())
	if next.combined == nil || len(next.combined.points) != 1 || next.originalRequest() != "Explain the lid" {
		t.Fatal("lost the last point")
	}
	e.settleCombined(next, "", false)
	fallback := e.tracker.Begin("", false)
	q.bindResume(fallback, q.next())
	if fallback.combined != nil || fallback.originalRequest() != "Explain the lid" {
		t.Fatal("invalid output did not use the safe fallback")
	}
	e.finishObligation(fallback, "The lid reduces evaporation.")
	if q.pending() {
		t.Fatal("replayed the completed point")
	}
}

func TestCombinedASRDoesNotSplitShortPrefix(t *testing.T) {
	var q obligationQueue
	if q.holdShortPrefix(false, "", 40) {
		t.Fatal("changed ordinary recognition")
	}
	q.stack = append(q.stack, &speechObligation{})
	for _, text := range []string{"", "那", "那，真"} {
		if !q.holdShortPrefix(false, text, 40) || q.holdShortPrefix(false, text, 120) || q.holdShortPrefix(true, text, 40) {
			t.Fatalf("bad early final guard for %q", text)
		}
	}
	if q.holdShortPrefix(false, "那真空是什么", 40) {
		t.Fatal("held a substantive hypothesis")
	}
}
