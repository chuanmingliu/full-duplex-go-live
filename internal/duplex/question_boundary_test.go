package duplex

import (
	"strings"
	"testing"

	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/chuanmingliu/golive/internal/tools"
)

// Split at every rune. A provider may return a question and an answer in
// the same delta, or the punctuation may arrive alone in a later one.
func TestQuestionBoundary(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"您刚才想问的是续保保费的事吧？出险多，来年保费会受影响。", "您刚才想问的是续保保费的事吧？"},
		{"好的，按400万，对吗？那我先替您算一下。", "好的，按400万，对吗？"},
		{"您想调整到多少。可以先试试更高的。", "您想调整到多少。"},
		{"杯盖能减少散热。需要我举个例子吗？比如水杯。", "杯盖能减少散热。需要我举个例子吗？"},
		{"Which example should I use? Here is the first one.", "Which example should I use?"},
		{"Would you like more detail? I'll start with the lid.", "Would you like more detail?"},
		{"您想讲哪类？", "您想讲哪类？"},
		{"您说的是“可以吗？”这句话。", ""},
		{"好的，我听到你说今天天气怎么样。让我确认一下。", ""},
		{"我听到您说一共多少钱。总共五百元。", ""},
		{"您刚才问的是一共多少钱。总共五百元。", ""},
		{"您刚才问的是一共多少钱吗？总共五百元。", "您刚才问的是一共多少钱吗？"},
		{"比如说，您选哪一个？这是个选择题。", ""},
		{"什么是真空？气体很少的空间。", ""},
		{"为什么？因为杯盖减少了散热。", ""},
		{"What is insulation? It slows heat transfer.", ""},
		{"The page says \"Do you agree?\" at the top.", ""},
		{"Go to https://example.org/help?topic=one for your answer.", ""},
		{"这份方案总共11088.2元。接着说区别。", ""},
		{"什么是真空？气体很少的空间。您要听例子吗？举个例子。", "什么是真空？气体很少的空间。您要听例子吗？"},
	} {
		t.Run(tc.input, func(t *testing.T) {
			want := tc.want
			if want == "" {
				want = tc.input
			}
			for i := range tc.input {
				p, stop := replyThroughQuestion("", tc.input[:i])
				if !stop {
					var s string
					s, stop = replyThroughQuestion(p, tc.input[i:])
					p += s
				}
				if p != want || stop != (tc.want != "") {
					t.Fatalf("split %d got %q stop=%v", i, p, stop)
				}
			}
		})
	}
}

func TestDanglingLeadCannotAnswerOrRepeat(t *testing.T) {
	for _, wait := range []bool{false, true} {
		e, _ := newLateContinuationTest(t)
		e.opts.Cfg.Duplex.InterruptionRecovery = true
		e.awaitingReply = wait
		previous := e.tracker.Current()
		if wait {
			e.enqueueSpeech(live.InterruptionContext{ItemID: "other", Request: "杯盖的作用是什么？", Segment: "杯盖减少蒸发。"})
		}
		for _, s := range []string{"那。", "那么…", "那我想，"} {
			e.startSpeculativeTurn(s)
			e.onFinalTranscript(nil, s)
			if e.tracker.Current() != previous || e.liveSpeculation() != nil || e.awaitingReply != wait || e.obligations.pending() != wait {
				t.Fatalf("a lead changed the turn, question or unfinished work, text=%q waiting=%v", s, wait)
			}
		}
		for _, s := range []string{"那？", "那我怎么办？", "那我想调高保额。", "然后呢？", "好。", "对。", "那就这样吧。", "不过还有个问题。", "那就继续。"} {
			if e.danglingLead(s) {
				t.Errorf("swallowed %q", s)
			}
		}
		e.opts.Cfg.Duplex.InterruptionRecovery = false
		if e.danglingLead("那。") {
			t.Fatal("disabled recovery changed caller recognition")
		}
	}
}

func TestWaitingAnswerDoesNotStorePostQuestionDraft(t *testing.T) {
	e, _ := newLateContinuationTest(t)
	e.opts.Cfg.Duplex.InterruptionRecovery = true
	e.tools = &toolState{byName: map[string]tools.Tool{"lookup": {Name: "lookup"}}}
	call := provider.ToolCall{ID: "c", Name: "lookup", Arguments: `{"key":"abc","` + tools.WaitingAnswerField + `":"您是想问刚才的例子吗？我再从头说一遍。"}`}
	out := e.collectWaitingAnswer(e.tracker.Current(), []provider.ToolCall{call})
	if e.waitingAnswer == nil || e.waitingAnswer.text != "您是想问刚才的例子吗？" || len(out) != 1 ||
		strings.Contains(out[0].Arguments, tools.WaitingAnswerField) || !strings.Contains(out[0].Arguments, "abc") {
		t.Fatal("tool argument or waiting reply was wrong")
	}
}

func TestQuestionBoundaryCheckoutFallback(t *testing.T) {
	f := &phoneReply{purchase: true}
	for i := range checkoutHelp {
		f.checkoutUsed[i] = true
	}
	first := f.fallback("不对")
	f.previous = NormalizePhrase(first)
	second := f.fallback("不是这样")
	if first == second || !strings.HasSuffix(first, "？") || !strings.HasSuffix(second, "？") {
		t.Fatalf("unexpected checkout prompts %q and %q", first, second)
	}
}
