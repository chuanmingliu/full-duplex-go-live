package duplex

import (
	"testing"

	"github.com/chuanmingliu/golive/internal/provider"
)

func TestDeclinedRiderInquiry(t *testing.T) {
	for _, input := range []string{"先不加，我就问问。", "那这项暂时不加了，我只是想了解一下。", "我就问一下，这个不用加。"} {
		for _, committed := range []bool{false, true} {
			e := quotedTierEngine()
			e.history = []provider.Message{{Role: provider.RoleAssistant, Content: "这是可以单独选的附加险。"}}
			if committed {
				e.history = append(e.history, provider.Message{Role: provider.RoleUser, Content: input})
			}
			before, version := e.memorySnapshot()
			turn := &Turn{Transcript: input}
			if got := e.directQuoteReply(turn); got != "好，先不加。" || !turn.ackOnly {
				t.Errorf("%q committed=%v got %q", input, committed, got)
			}
			if after, v := e.memorySnapshot(); v != version || string(after) != string(before) || e.tools.quoteRevision != nil || e.tools.async != 0 {
				t.Fatal("informational reply changed the plan")
			}
		}
	}
}

func TestDeclinedRiderInquiryRequiresStandaloneRequest(t *testing.T) {
	for _, input := range []string{"先不加。", "我就问问。", "先不加，我就问问？", "先不加，我就问问要多少钱。", "我只是问一下，先不加，再帮我改三者。", "取消附加险，我就问问。", "先不加微信，我就问问。"} {
		e := quotedTierEngine()
		e.history = []provider.Message{{Role: provider.RoleAssistant, Content: "这是附加险。"}}
		turn := &Turn{Transcript: input}
		if got := e.directQuoteReply(turn); got != "" || turn.ackOnly {
			t.Errorf("consumed %q with %q", input, got)
		}
	}
	for name, prepare := range map[string]func(*Engine, *Turn){
		"unfinished": func(e *Engine, _ *Turn) { e.tools.quoteDelivery.status = "paused" },
		"unrelated":  func(e *Engine, _ *Turn) { e.history[0].Content = "您需要加微信吗？" },
		"stale": func(e *Engine, _ *Turn) {
			e.history = append(e.history, provider.Message{Role: provider.RoleUser, Content: "先等一下。"})
		},
		"revision":   func(e *Engine, _ *Turn) { e.tools.quoteRevision = &pendingQuoteRevision{ID: "revision"} },
		"unresolved": func(e *Engine, _ *Turn) { e.tools.unresolvedQuoteRequests = []unresolvedQuoteRequest{{}} },
		"cut":        func(e *Engine, _ *Turn) { e.tools.lastResultCut = true },
		"split":      func(_ *Engine, turn *Turn) { turn.questionPrefix = "那三者呢？" },
		"waiting":    func(_ *Engine, turn *Turn) { turn.waitingTask = "pending" },
		"callback":   func(_ *Engine, turn *Turn) { turn.QuoteResult = true },
	} {
		e := quotedTierEngine()
		e.history = []provider.Message{{Role: provider.RoleAssistant, Content: "这是附加险。"}}
		turn := &Turn{Transcript: "先不加，我就问问。"}
		prepare(e, turn)
		if got := e.directQuoteReply(turn); got != "" || turn.ackOnly {
			t.Errorf("%s bypassed by %q", name, got)
		}
	}
}
