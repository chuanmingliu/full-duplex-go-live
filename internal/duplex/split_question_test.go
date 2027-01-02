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
		{"那，车损险这块。", "保额。", true},
		{"那, 杯子这块。", "容量。", true},
		{"那，材料这块儿。", "密度。", true},
		{"那，车损险这块。", "免赔额是什么意思？", false},
		{"那，解释车损险这块。", "保额。", false},
		{"那，三者险呢，车损险这块。", "保额。", false},
		{"那，杯子这块。", "还有温度。", false},
		{"那，车损险这块。", "保，额。", false},
		{"那要是报了保险。", "第二年续保会不会涨？", true},
		{"要是杯盖没拧紧", "水会不会漏？", true},
		{"杯盖没拧紧。", "水会不会漏？", false},
		{"要是杯盖没拧紧？", "水会不会漏？", false},
		{"要是杯盖没拧紧，怎么办。", "水会不会漏？", false},
		{"如果气温低，杯盖没拧紧。", "水会不会漏？", false},
		{"要是水会不会漏。", "盖子会不会掉？", false},
		{"要是帮我改了。", "价格会不会涨？", false},
		{"要是杯盖没拧紧。", "另外水会不会漏？", false},
		{"要是杯盖没拧紧。", "对了房价会不会涨？", false},
		{"要是杯盖没拧紧。", "水会不会漏，能赔？", false},
		{"要是杯盖没拧紧。", "水会不会漏？能赔？", false},
		{"要是杯盖没拧紧。", "水会不会漏还是烫？", false},
		{"要是杯盖没拧紧。", "请看水会不会漏。", false},
		{"要是杯盖没拧紧。", "讲讲水会不会漏。", false},
		{"要是杯盖没拧紧。", "水会不会漏会不会烫？", false},
		{"车损险这块儿。", "保额。", true},
		{"杯壁这块。", "厚度。", true},
		{"讲讲杯壁这块。", "厚度。", false},
		{"杯壁这块？", "厚度。", false},
		{"杯壁这块。", "容量是多少？", false},
		{"车损险这块儿。", "重新报价。", false},
		{"那车身被划了。", "没撞车那种。", true},
		{"没撞车那种。", "能赔吗？", true},
		{"那车身被划了，没撞车那种。", "能赔吗？", true},
		{"没有密封圈那种。", "能用吗？", true},
		{"请介绍没撞车那种。", "能赔吗？", false},
		{"那车身被划了，没撞车那种。", "玻璃能赔吗？", false},
		{"杯盖破了。", "没问题，另外那种。", false},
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
			if got := splitQuestionTail(&cp, tc.tail); got != tc.joined {
				t.Fatalf("joined = %v, want %v", got, tc.joined)
			}
			cp.Completed = "第一点已经讲完。"
			if splitQuestionTail(&cp, tc.tail) {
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

func TestFollowupNeedsAnUnfinishedPremise(t *testing.T) {
	for _, pair := range [][2]string{
		{"那要是报了保险。", "第二年，续保，会不会涨？"},
		{"那要是报了保险。", "另外，会不会涨？"},
		{"要是杯盖没拧紧。", "水，会不会漏，保温呢？"},
		{"定损完了之后怎么办？", "赔付大概多久到账？"},
		{"帮我查查定损之后。", "赔付大概多久到账？"},
		{"定损完了之后。", "另外，赔付多久到账？"},
		{"定损完了之后。", "赔付多久到账，保费有变化吗？"},
		{"定损完了之后。", "先给我报价。"},
		{"定损完了之后。", "换个问题，水多久能烧开？"},
		{"我有个问题，定损之后。", "多久能到账？"},
	} {
		if splitQuestionTail(&live.InterruptionContext{Request: pair[0]}, pair[1]) {
			t.Errorf("swallowed a separate request %q / %q", pair[0], pair[1])
		}
	}
}

func TestObligationDetachedFragments(t *testing.T) {
	for _, parts := range [][]string{
		{"定损完了之后。", "赔付，大概多久到账？"},
		{"水烧开以后。", "多久能放凉？"},
		{"那要是报了保险。", "第二年续保会不会涨？"},
		{"那要是报了保险。", "第二年续保，会不会涨？"},
		{"要是杯盖没拧紧。", "水, 会不会漏？"},
		{"要是杯盖没拧紧", "水会不会漏？"},
		{"车损险这块儿。", "保额。"},
		{"那车身被划了。", "没撞车那种。", "能赔吗？"},
	} {
		t.Run(parts[0], func(t *testing.T) {
			opts := quoteConfig()
			opts.Cfg.Duplex.InterruptionRecovery = true
			e := New(opts, Deps{LLM: obligationModel{}})
			defer e.Close()
			e.enqueueSpeech(live.InterruptionContext{ItemID: "earlier", Request: "解释光的折射。"})
			for _, part := range parts {
				turn := e.beginCallerTurn(part, false)
				e.commitTurn(turn)
				if turn.Transcript != part || len(e.obligations.stack) != 1 || e.obligations.next().checkpoint.ItemID != "earlier" {
					t.Fatalf("changed the transcript or scheduled a duplicate at %q", part)
				}
				turn.AppendResponse("这部分的情况是")
				e.captureInterruption()
			}
			e.commitTurn(e.beginCallerTurn("那气压呢？", false))
			if len(e.obligations.stack) != 2 || NormalizePhrase(e.obligations.next().checkpoint.Request) != NormalizePhrase(strings.Join(parts, "")) {
				t.Fatal("expected one joined question plus the earlier obligation")
			}
		})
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
