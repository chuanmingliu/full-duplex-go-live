package duplex

import (
	"strings"
	"testing"
)

func TestSplitQuoteDirectionsSurviveQuestion(t *testing.T) {
	e, task, _, turn := coalescedQuote(t)
	e.opts.Cfg.Duplex.QuoteInterruptionRecovery = true
	for _, text := range []string{"算完先说一声算好了。", "再说，方案的保障范围。", "最后报总价。", "算完告诉我，再说方案的保障范围，最后报总价。"} {
		turn.Transcript = text
		if reply := e.pendingQuoteDirection(turn); reply == "" || strings.Contains(reply, "算好了") {
			t.Fatalf("bad pending reply for %q: %q", text, reply)
		}
		e.rememberQuoteScope(turn)
	}
	for _, text := range []string{"免赔额是什么意思？", "最后报总价，三者改成四百万。", "算完告诉我，另外车损险赔什么？"} {
		turn.Transcript = text
		if reply := e.pendingQuoteDirection(turn); reply != "" {
			t.Fatalf("blocked independent request %q", text)
		}
	}
	if s := e.tools.readoutScope; s.task != task.ID || s.priceOnly {
		t.Fatalf("lost pending coverage: %+v", s)
	}
	turn.Transcript = "只说总价。"
	e.rememberQuoteScope(turn)
	if !e.tools.readoutScope.priceOnly {
		t.Fatal("did not narrow scope")
	}
	turn.Transcript = "交强险保什么？"
	e.rememberQuoteScope(turn)
	if !e.tools.readoutScope.priceOnly {
		t.Fatal("product question widened the callback")
	}
	turn.Transcript = "再说方案的保障范围。"
	e.rememberQuoteScope(turn)
	if e.tools.readoutScope.priceOnly {
		t.Fatal("explicit plan direction was ignored")
	}
	task.Cancel()
	turn.Transcript = "最后报总价。"
	if e.pendingQuoteDirection(turn) != "" {
		t.Fatal("used cancelled task")
	}
}

func TestClosedQuoteKeepsFactsAndSkipsActiveInstructions(t *testing.T) {
	e, cb := freeQuote(t)
	e.noteQuotePlayback(cb, PlaybackReport{SpokenText: "合计4543元。"}, false)
	note := e.quoteRecoveryPrompt(&Turn{ID: "ask", Transcript: "怎么报案？"})
	if strings.Contains(note, "queued 表示") || !strings.Contains(note, "4543") || !strings.Contains(note, "complete") {
		t.Fatal("wrong post-delivery instructions", note)
	}
}

func TestExplicitQuestionBeforeASRFinal(t *testing.T) {
	for _, q := range []string{"免赔额是什么意思啊", "怎么赔呀？", "这个要多久呢。"} {
		if !completeQuestion.MatchString(q) {
			t.Fatalf("missed explicit question %q", q)
		}
	}
	for _, part := range []string{"我是说啊", "要是出了事故", "保额是多少万的那种"} {
		if completeQuestion.MatchString(part) {
			t.Fatalf("speculating on fragment %q", part)
		}
	}
}

func TestPendingQuoteDirectionsIgnorePausesInsideClauses(t *testing.T) {
	e, task, _, turn := coalescedQuote(t)
	e.opts.Cfg.Duplex.QuoteInterruptionRecovery = true
	for _, txt := range []string{
		"再说，方案的保障范围，最后报总价。",
		"再说方案的保障范围最后报总价",
		"算完，先说一声算好了。再讲一下，这份方案的保障范围，最后再报合计。",
	} {
		turn.Transcript = txt
		if got := e.pendingQuoteDirection(turn); got == "" || strings.Contains(got, "算好了") {
			t.Errorf("unhandled order instruction %q: %q", txt, got)
		}
		e.rememberQuoteScope(turn)
		if e.tools.readoutScope.task != task.ID || e.tools.readoutScope.priceOnly {
			t.Fatal("missing coverage scope")
		}
	}
	for _, txt := range []string{"再说方案的保障范围，三者改四百万，最后报总价。", "再说方案的保障范围，交强险要买吗？", "别再说方案的保障范围，最后报总价。"} {
		turn.Transcript = txt
		if got := e.pendingQuoteDirection(turn); got != "" {
			t.Fatalf("swallowed %q", txt)
		}
	}
}
