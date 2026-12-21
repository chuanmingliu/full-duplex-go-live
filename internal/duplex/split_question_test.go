package duplex

import (
	"strings"
	"testing"

	"github.com/chuanmingliu/golive/internal/live"
)

func TestObligationSplitQuestion(t *testing.T) {
	for _, tc := range []struct {
		first, tail string
		joined      bool
	}{
		{"多拍几个角度够不够？", "还是？", true},
		{"那玻璃险是单独买的？", "还是包含。", true},
		{"这个杯盖是拧开的？", "还是按的？", true},
		{"就是小剐蹭。", "一般怎么报？", true},
		{"那发票呢？", "能开吗？", true},
		{"那杯盖呢？", "可以拆吗？", true},
		{"那玻璃，单独碎了。", "算车损吗？", true},
		{"那杯盖呢？", "真空是什么？", false},
		{"你能帮我解释一下吗？", "能开吗？", false},
		{"那如果我车被剐蹭了。", "要怎么？", true},
		{"那玻璃单独碎了，比如被石子崩了。", "车损险赔吗？", true},
		{"如果杯盖破了。", "还能用吗？", true},
		{"请告诉我发生什么了。", "还能用吗？", false},
		{"杯盖破了。", "还有杯壁呢？", false},
		{"讲讲温度怎么变了。", "还能用吗？", false},
		{"多久了？", "还要等吗？", false},
		{"保额是什么？", "免赔额呢？", false},
		{"解释一下真空。", "还是？", false},
		{"讲讲杯壁和杯盖的区别？", "还是先说温度。", false},
		{"这个杯盖是拧开的？", "还是讲讲杯壁。", false},
		{"这个杯盖是拧开的？", "还是算了。", false},
		{"先算一下保费，顺便说说车损？", "还是包含？", false},
		{"这个杯盖是拧开的？", "还是先报价。", false},
		{"这个杯盖是拧开的？", "还有保温时间呢？", false},
		{"这个杯盖是拧开的？", "怎么清洗？", false},
		{"就是小剐蹭。", "保额是什么意思？", false},
	} {
		t.Run(tc.first+tc.tail, func(t *testing.T) {
			cp := live.InterruptionContext{Request: tc.first, Segment: "先说第一步，"}
			if got := splitQuestionTail(&cp, NormalizePhrase(tc.tail)); got != tc.joined {
				t.Fatalf("joined = %v, want %v", got, tc.joined)
			}
			cp.Completed = "第一点已经讲完。"
			if splitQuestionTail(&cp, NormalizePhrase(tc.tail)) {
				t.Fatal("merged after a completed clause")
			}
		})
	}
}

func TestObligationSplitQuestionInterruptedAgain(t *testing.T) {
	opts := quoteConfig()
	opts.Cfg.Duplex.InterruptionRecovery = true
	e := New(opts, Deps{LLM: obligationModel{}})
	defer e.Close()
	e.enqueueSpeech(live.InterruptionContext{ItemID: "earlier", Request: "解释一下真空。"})
	ask := func(input string) *Turn {
		turn := e.beginCallerTurn(input, false)
		e.commitTurn(turn)
		return turn
	}
	first := ask("这个杯盖是拧开的？")
	first.AppendResponse("需要拧开。")
	e.captureInterruption()
	next := ask("还是按的？")
	if len(e.obligations.stack) != 1 || e.obligations.stack[0].checkpoint.ItemID != "earlier" {
		t.Fatal("enqueued a second answer or dropped older work")
	}
	if next.Transcript != "还是按的？" {
		t.Fatal("caller transcript was rewritten")
	}
	next.AppendResponse("是拧开的。")
	e.captureInterruption()
	ask("那杯壁呢？")
	if len(e.obligations.stack) != 2 {
		t.Fatalf("expected old point plus one merged question, got %d", len(e.obligations.stack))
	}
	cp := e.obligations.stack[1].checkpoint
	if !strings.Contains(cp.Request, "杯盖") || !strings.Contains(cp.Request, "还是按的") {
		t.Fatalf("lost one half of the single question: %+v", cp)
	}
}

func TestObligationSplitQuestionKeepsRetryOwner(t *testing.T) {
	opts := quoteConfig()
	opts.Cfg.Duplex.InterruptionRecovery = true
	e := New(opts, Deps{LLM: obligationModel{}})
	defer e.Close()
	e.enqueueSpeech(live.InterruptionContext{ItemID: "original", Request: "杯盖是拧开的？"})
	o := e.obligations.next()
	owner := e.tracker.Begin("", false)
	e.obligations.bindResume(owner, o)
	e.commitTurn(owner)
	e.pendingInterruption = &live.InterruptionContext{
		ItemID: owner.ID, Revision: owner.Revision, Request: owner.originalRequest(), Segment: "要拧开。",
	}
	next := e.beginCallerTurn("还是按的？", false)
	e.commitTurn(next)
	if len(e.obligations.stack) != 1 || e.obligations.next() != o || o.owner != nil ||
		o.checkpoint.Segment != "要拧开。" || next.questionPrefix != "" {
		t.Fatalf("interrupted retry did not settle on its own checkpoint: %+v", o)
	}
}

func TestPhoneReplyOnlyFinishesFullyExplainedPair(t *testing.T) {
	for _, tc := range []struct {
		request, first, tail string
		stop                 bool
	}{
		{"帮我查一下订单，顺便讲讲杯壁，和杯盖的区别。", "杯盖是用来密封的，杯壁是阻隔热量的。", "杯盖管密封，杯壁管隔热。", true},
		{"帮我按三者三百万算一下保费，顺便讲讲车损险和三者险的区别。", "三者险是赔别人的，车损险是赔自己车的。", "三者险管您撞到别人的车，车损险保自己车。", true},
		{"先解释导热，顺便讲讲杯壁和杯盖的区别。", "杯壁负责隔热，杯盖用来密封。", "杯壁能阻隔热传导。", false},
		{"顺便讲讲车损险，和三者险的区别？", "车损险保的是您自己这辆车，三者险保的是您撞到别人的车和人。", "车损险是自己车受损，三者险是赔对方。", true},
		{"讲讲杯壁和杯盖的区别。", "杯壁负责隔热。杯盖则用来密封。", "杯壁是隔热的，杯盖是密封的。", true},
		{"讲讲杯壁和杯盖的区别。", "杯壁负责隔热。杯盖则用来密封。", "但有例外。", false},
		{"讲讲杯壁和杯盖的区别。", "杯壁和杯盖是两个不同部件。", "杯壁负责隔热，杯盖用来密封。", false},
		{"讲讲杯壁和杯盖的区别。", "杯壁负责隔热。", "杯盖则用来密封。", false},
		{"讲讲杯壁和杯盖的区别，再举例。", "杯壁负责隔热。杯盖用来密封。", "比如热茶。", false},
		{"讲讲杯壁和杯盖的区别。", "杯壁是隔热的，杯盖是密封的，", "二者都很重要。", false},
	} {
		for _, stream := range []bool{false, true} {
			f := newPhoneReply(true, tc.request)
			var got string
			if stream {
				for _, r := range tc.first + tc.tail {
					got += f.push(string(r), false)
				}
			} else {
				got = f.push(tc.first+tc.tail, false)
			}
			got += f.finish(tc.request, true)
			want := tc.first
			if !tc.stop {
				want += tc.tail
			}
			if got != want {
				t.Errorf("%s stream %v: got %q want %q", tc.request, stream, got, want)
			}
		}
	}
}

func TestObligationQualifyingDetailAcrossThreeFinals(t *testing.T) {
	opts := quoteConfig()
	opts.Cfg.Duplex.InterruptionRecovery = true
	e := New(opts, Deps{LLM: obligationModel{}})
	defer e.Close()
	e.enqueueSpeech(live.InterruptionContext{ItemID: "earlier", Request: "解释光的折射。"})
	for _, fragment := range []string{"那杯盖松了。", "没别的变化。", "这种情况。"} {
		turn := e.beginCallerTurn(fragment, false)
		e.commitTurn(turn)
		if len(e.obligations.stack) != 1 || e.obligations.stack[0].checkpoint.ItemID != "earlier" {
			t.Fatal("scheduled a second answer for an unfinished premise")
		}
		turn.AppendResponse("需要拧紧杯盖。")
		e.captureInterruption()
	}
	cp := e.pendingInterruption
	if cp == nil || !strings.Contains(cp.Request, "杯盖松了，没别的变化，这种情况") {
		t.Fatalf("lost prior context on third cut: %+v", cp)
	}
	e.commitTurn(e.beginCallerTurn("那气压呢？", false))
	if len(e.obligations.stack) != 2 {
		t.Fatal("independent question consumed earlier request")
	}
}

func TestComparisonPlaybackReceipts(t *testing.T) {
	request := "帮我查订单，顺便讲讲杯壁和杯盖的区别。"
	c := simpleSpokenComparison(request)
	if c == nil {
		t.Fatal("missed comparison after operation")
	}
	first := "一会儿就出来。杯壁负责隔热，"
	second := "比如减少热传导；杯盖则用来密封。"
	text := first + second + "举个例子。"
	ends := c.boundaries(text)
	if len(ends) != 2 || text[:ends[0]] != first || text[ends[0]:ends[1]] != second {
		t.Fatalf("boundaries %+v", ends)
	}
	cp := live.InterruptionContext{Request: request, Completed: first, Segment: second}
	if !needsSeparateAnswer(&cp, "新的问题") {
		t.Fatal("credited a cut side")
	}
	cp.Completed = first + second
	cp.Segment = "举个例子。"
	if needsSeparateAnswer(&cp, "新的问题") {
		t.Fatal("reopened a fully spoken comparison")
	}
	if comparisonHeard("讲讲杯壁和杯盖的区别，再举例。", cp.Completed) {
		t.Fatal("lost requested example")
	}
	if comparisonHeard(request, "杯壁和杯盖是不同的部件。") {
		t.Fatal("credited a mere mention")
	}
}
