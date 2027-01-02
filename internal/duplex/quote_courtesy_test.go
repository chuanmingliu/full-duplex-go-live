package duplex

import "testing"

// The next caller turn may arrive before the invitation has produced
// any audio. Acknowledging a receipt must not generate a second prompt
// once the caller has taken the floor.
func TestQuoteFeedbackDoesNotResumeAfterReceipt(t *testing.T) {
	for _, draft := range []string{
		"嗯，好的。",
		"您更倾向哪档方案呢？",
		"嗯，那您觉得这份方案怎么样？",
		"这个报价方案您觉得怎么样？",
		"两个方案您都听到了，那您看这个报价还合适吗？",
		"您听到了就好，那您觉得这个价格怎么样？",
	} {
		e, _, _, turn := coalescedQuote(t)
		e.opts.Cfg.Duplex.InterruptionRecovery = true
		turn.Transcript = "两个都听到了。"
		turn.mu.Lock()
		turn.streamingDraft = draft
		turn.mu.Unlock()
		e.captureInterruption()
		next := e.beginCallerTurn("请问。", false)
		e.commitTurn(next)
		if next.interruption != nil || e.obligations.pending() {
			t.Errorf("feedback %q became unfinished work: %+v", draft, next.interruption)
		}
	}
}

func TestQuoteFeedbackPreservesUnfinishedContent(t *testing.T) {
	for _, tc := range []struct{ caller, draft string }{
		{"两个都听到了？", "这个报价方案您觉得怎么样？"},
		{"可以？", "那您觉得这个报价怎么样？"},
		{"两个都没听到。", "那您觉得这个报价怎么样？"},
		{"两个都听到了，哪个更划算？", "您更倾向哪档方案呢？"},
		{"两个都听到了。", "这个报价方案您觉得怎么样？差价是180元。"},
		{"两个都听到了。", "您听到了就好，那您确认选三百万这档吗？"},
		{"两个都听到了。", "您听到了就好，投保前还要核对生效日期。"},
		{"两个都听到了。", "您看这个报价还合适的话，是否确认投保？"},
		{"好的。", "您确认要改成共享保额吗？"},
	} {
		if courtesyInvitation(tc.caller, tc.draft) {
			t.Errorf("discarded %q / %q", tc.caller, tc.draft)
		}
	}
}

func TestStandaloneHeardQuoteReceipt(t *testing.T) {
	e := confirmationEngine()
	e.tools.quotedSelection = true
	const receipt = "两个都听到了。"
	if !e.heardQuoteReceipt(receipt) {
		t.Fatal("missed standalone receipt")
	}
	for _, input := range []string{"两个都听到了？", "两个都没听到。", "两个都听到了，差多少？", "听到了，改成四百万。", "好的。", "请问。"} {
		if e.heardQuoteReceipt(input) {
			t.Errorf("short-circuited %q", input)
		}
	}
	e.tools.quoteRevision = &pendingQuoteRevision{ID: "change"}
	if e.heardQuoteReceipt(receipt) {
		t.Fatal("bypassed pending revision")
	}
	e.tools.quoteRevision = nil
	e.tools.quotedSelection = false
	e.tools.lastResult = nil
	if e.heardQuoteReceipt(receipt) {
		t.Fatal("assumed a quote before pricing")
	}
}
