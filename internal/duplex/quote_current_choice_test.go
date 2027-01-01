package duplex

import (
	"strings"
	"testing"
)

func TestCurrentChoiceReply(t *testing.T) {
	e := quotedTierEngine()
	if _, err := e.tools.memory.Patch([]byte(`{"quote":{"三者险":"300万"}}`)); err != nil {
		t.Fatal(err)
	}
	task := e.tools.lastResult
	task.Request.Memory, task.Request.MemoryVersion = e.memorySnapshot()
	task.Result.Output = []byte(strings.ReplaceAll(tierReceipt, "200万", "300万"))
	before, version := e.memorySnapshot()
	for _, input := range []string{"好的，小崔，那我就选三百万那个方案。", "小翠，我选300万那档。", "就选三百万的吧。"} {
		e.requestedLiability.hear(input, e.liabilityOptions())
		if got := e.currentChoiceReply(&Turn{Transcript: input}); got != "好，三者险就按300万。" {
			t.Errorf("choice %q got %q", input, got)
		}
	}
	after, v := e.memorySnapshot()
	if version != v || string(before) != string(after) || e.tools.quoteRevision != nil || e.tools.async != 0 {
		t.Fatal("acknowledgement changed the plan")
	}
}

func TestCurrentChoiceDoesNotTakeOverAnotherRequest(t *testing.T) {
	for _, ask := range []string{"我选四百万那个方案。", "选三百万的吧。", "我选两百万吗？", "如果选两百万呢？",
		"我不选两百万。", "我选20.0万。", "我选两百万，是多少钱？", "我选两百万，再改车损。", "我选两百万，帮我投保。", "我选两百万。请问，怎么称呼您？"} {
		if got := quotedTierEngine().currentChoiceReply(&Turn{Transcript: ask}); got != "" {
			t.Errorf("%q got %q", ask, got)
		}
	}
	for _, change := range []func(*Engine){
		func(e *Engine) { e.tools.lastResultCut = true },
		func(e *Engine) { e.tools.lastResultComplete = false },
		func(e *Engine) { e.tools.quoteRevision = &pendingQuoteRevision{} },
		func(e *Engine) { e.tools.unresolvedQuoteRequests = []unresolvedQuoteRequest{{ID: "edit"}} },
		func(e *Engine) { e.tools.quoteDelivery.status = "paused" },
		func(e *Engine) { e.requestedLiability.displaced = true },
		func(e *Engine) { _, _ = e.tools.memory.Patch([]byte(`{"quote":{"车损险":false}}`)) },
	} {
		e := quotedTierEngine()
		change(e)
		if got := e.currentChoiceReply(&Turn{Transcript: "我选两百万的吧。"}); got != "" {
			t.Error(got)
		}
	}
}
