package duplex

import (
	"context"
	"strings"
	"testing"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/chuanmingliu/golive/internal/provider/mock"
)

func TestRecoveryProgressPlayedPrefix(t *testing.T) {
	const heard = "车损险本身没有固定免赔额，"
	const rest = "赔多少看合同条款；不过可以加绝对免赔率这个附加项，有5%、10%、15%、20%四档，选了之后对应部分由您自己承担。"
	const rate = "这个比例是10.5%，"
	for _, tc := range []struct{ complete, next, want string }{
		{heard, heard + rest, rest},
		{heard + "赔多少看合同条款；", heard + rest, strings.TrimPrefix(rest, "赔多少看合同条款；")},
		{heard, "车损险本身有固定免赔额，", "车损险本身有固定免赔额，"},
		{rate, "这个比例是10.55%，", "这个比例是10.55%，"},
		{rate, "这个比例是10.5元，", "这个比例是10.5元，"},
		{"The amount is 12,000.", "The amount is 12,001.", "The amount is 12,001."},
		{heard, strings.TrimSuffix(heard, "，"), strings.TrimSuffix(heard, "，")},
		{heard, rest + heard, rest + heard},
	} {
		for i := 0; i <= len(tc.next); i++ {
			f := newResumeRepeatFilter([]provider.Message{{Role: provider.RoleAssistant, Content: "单独的玻璃破损要看条款。"}})
			f.played = completedClauses(tc.complete)
			got := f.Push(tc.next[:i]) + f.Push(tc.next[i:]) + f.Flush()
			if got != tc.want {
				t.Fatalf("split %d: got %q, want %q", i, got, tc.want)
			}
		}
	}
}

func TestRecoveryProgressStallsStayWithOneRequest(t *testing.T) {
	e, _, _, _ := newAckHandoffTest(t)
	e.opts.Delegation = live.DelegationResponses
	e.opts.Cfg.Duplex.InterruptionRecovery = true
	e.deps.LLM = mock.NewLLM()
	q := &e.obligations
	const request = "讲讲免赔额。"
	const phrase = "绝对免赔率选了之后，"
	const tail = "对应的部分由您自己承担。"
	e.enqueueSpeech(live.InterruptionContext{ItemID: "original", Request: request, Segment: phrase, Draft: tail})
	for i, question := range []string{"玻璃呢？", "划痕呢？", "还需要发票吗？"} {
		if !q.pending() {
			t.Fatalf("parked before attempt %d", i)
		}
		owner := e.tracker.Begin("", false)
		q.bindResume(owner, q.next())
		e.commitTurn(owner)
		e.pendingInterruption = &live.InterruptionContext{ItemID: owner.ID, Revision: owner.Revision, Request: request, Completed: phrase, Segment: tail}
		e.commitTurn(e.beginCallerTurn(question, false))
		if len(q.stack) != 1 || q.stack[0].checkpoint.Completed != phrase || q.stack[0].checkpoint.Segment != tail {
			t.Fatal("lost the unspoken part or credited the same prefix twice")
		}
	}
	if q.pending() {
		t.Fatal("same answer forced again after consecutive identical cuts")
	}
	e.commitTurn(e.beginCallerTurn("发票要纸质的吗？", false))
	if q.pending() {
		t.Fatal("independent question reset the stall guard")
	}
	e.commitTurn(e.beginCallerTurn("继续讲。", false))
	if !q.pending() || q.next().checkpoint.Segment != tail {
		t.Fatal("explicit continuation did not unpark the remainder")
	}
}

func TestRecoveryProgressComparisonRequiresBothSides(t *testing.T) {
	e, _, _, _ := newAckHandoffTest(t)
	q := &e.obligations
	e.enqueueSpeech(live.InterruptionContext{ItemID: "original", Request: "讲讲杯壁和杯盖的区别。", Completed: "先说", Segment: "杯壁"})
	e.enqueueSpeech(live.InterruptionContext{ItemID: "interrupt", Request: "真空是什么？"})
	bind := func() *Turn {
		turn := e.tracker.Begin("", false)
		q.bindResume(turn, q.next())
		return turn
	}
	turn := bind()
	text := turn.combinedText(`{"1":"真空里气体很少，","2":"杯壁可以隔热，杯盖减少蒸发。"}`)
	pipe := &speechPipe{turn: turn, in: make(chan speechInput, 8), ctx: context.Background()}
	pipe.pushCombined(text)
	e.settleCombined(turn, "真空里气体很少，", true)
	second := bind()
	e.finishObligation(second, second.combinedText(`{"1":"杯盖能减少蒸发。"}`))
	if !q.pending() || q.next().remainder != "杯壁可以隔热。" {
		t.Fatal("one-sided rewrite lost the other subject")
	}
	last := bind()
	reply := last.combinedText(`{"1":"杯盖能减少蒸发。"}`)
	if reply != "杯壁可以隔热。" {
		t.Fatalf("missing side was not restored: %q", reply)
	}
	e.finishObligation(last, reply)
	if q.pending() {
		t.Fatal("both sides played but the comparison remains open")
	}
}

func TestRecoveryProgressForegroundNeedsCompleteEvidence(t *testing.T) {
	const answer = "杯盖导热所以发热。"
	for _, tc := range []struct {
		spoken string
		keep   bool
	}{
		{"我慢点讲。" + answer, false},
		{"并不是" + answer, true},
		{"我慢点讲。杯盖导热所以", true},
		{"我慢点讲。杯盖不导热所以发热。", true},
	} {
		q := obligationQueue{stack: []*speechObligation{{checkpoint: live.InterruptionContext{Request: "杯盖为什么发热？", Draft: answer}}}}
		q.settleForeground(tc.spoken)
		if q.pending() != tc.keep {
			t.Fatalf("wrong retirement after %q", tc.spoken)
		}
	}
}

func TestRecoveryProgressDirectClauseGuards(t *testing.T) {
	for _, tc := range []struct {
		detail string
		allow  bool
	}{
		{"保己车。", true},
		{"保的是自己的车。", true},
		{"赔5000元。", false},
		{"限额五十万。", false},
		{"已经取消。", false},
		{"改成全保。", false},
		{"请您付款。", false},
		{"保己车，另加玻璃。", false},
	} {
		remaining := "车损险" + tc.detail
		b := &combinedResume{points: []live.InterruptionContext{{Request: "讲讲车损险和三者险的区别。"}}}
		b.remaining[0] = remaining
		if got := b.fixedComparison(); (got != "") != tc.allow {
			t.Fatalf("unexpected direct continuation for %q: %q", remaining, got)
		}
	}
}

func TestRecoveryProgressDecimalIsNotAReceipt(t *testing.T) {
	e, turn := groupedQuestions(t)
	turn.combinedText(`{"1":"温差为10.5度，","2":"真空减少传导。","3":"杯盖减少蒸发。"}`)
	e.settleCombined(turn, "温差为105度，", true)
	if len(e.obligations.stack) != 3 {
		t.Fatal("a changed measurement was credited")
	}
}
