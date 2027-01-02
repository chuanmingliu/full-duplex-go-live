package duplex

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
)

// Only a standalone price question about an actual line on the delivered
// quote is eligible. A change, exclusion, limit question or comparison must
// still go through the normal model and confirmation flow.
var priceSuffix = regexp.MustCompile("^(?:的)?(?:保费|价格|费用)?(?:是多少|多少|多少钱|是多少元|是多少钱|多少元|要多少钱|多少块钱|呢)(?:啊|呀)?$")
var amountChoice = regexp.MustCompile("^[0-9]+(?:[.][0-9]+)?万(?:元)?$")

func linePriceReply(raw []byte, input string) string {
	var result struct {
		rememberedQuoteOption
		Status   string
		Currency string
		Variants []rememberedQuoteOption
	}
	if json.Unmarshal(raw, &result) != nil || result.Status != "quote" || result.Currency != "CNY" || result.Error != "" {
		return ""
	}
	text := strings.TrimPrefix(NormalizePhrase(input), "那")
	for _, item := range result.Lines {
		name := item.Coverage
		if name == "" || item.Premium == nil || *item.Premium < 0 || !strings.HasPrefix(text, name) {
			continue
		}
		suffix := strings.TrimPrefix(text, name)
		if !priceSuffix.MatchString(suffix) {
			continue
		}
		for _, opt := range append(result.Variants, result.rememberedQuoteOption) {
			if opt.Error != "" || slices.Contains(opt.Skipped, name) {
				return ""
			}
			matches := 0
			for _, line := range opt.Lines {
				if line.Coverage != name {
					continue
				}
				matches++
				if line.Premium == nil || *line.Premium != *item.Premium || line.Choice != item.Choice {
					return ""
				}
			}
			if matches != 1 {
				return ""
			}
		}
		price := quoteAmount(*item.Premium) + "元。"
		if suffix == "呢" && amountChoice.MatchString(item.Choice) {
			return name + "保额是" + item.Choice + "，保费是" + price
		}
		return name + "这项是" + price
	}
	return ""
}

// While a confirmed total is playing, a plain "I'll wait" asks for no
// new content. Acknowledge it locally and let maybeResumeQuoteTotal use
// the actual completed coverage and price receipts after that turn ends.
func (e *Engine) waitingDuringQuote(turn *Turn) bool {
	ts := e.tools
	if !quoteWaitAck.MatchString(NormalizePhrase(turn.Transcript)) || ts.quoteRevision != nil || len(ts.unresolvedQuoteRequests) != 0 || e.pendingQuoteID() != "" {
		return false
	}
	d := e.currentQuoteDelivery()
	if d == nil || d.total.owner == "" || d.total.amount == "" || (!d.automaticContinuation() && !(d.status == "pending" && d.total.pending)) ||
		d.task.Cancelled() || (ts.quoteTaskID != "" && (ts.quoteTaskID != d.task.ID || ts.quoteTaskRevision != ts.quoteRevisionSerial)) {
		return false
	}
	cp := turn.interruption
	return cp == nil || cp.ItemID == d.total.owner || cp.ItemID == d.initialTurn
}

// The tool guard also protects ambiguous questions like “算完赔我？”.
// Only answer delivery wording here, including the ASR homophone for 报.
var comparisonDeliveryTail = regexp.MustCompile(`(?:抱给?|找|联系|告知|说给)我$`)

func (e *Engine) directQuoteReply(turn *Turn) string {
	if turn == nil || !e.quoteConversation() {
		return ""
	}
	// A provider can call a tool before the ASR final resolves the retry.
	// The continuation inherits its caller's request but has no transcript.
	// Never apply this guard to the actual callback or an unfinished answer.
	if turn.Transcript == "" {
		if turn.continuationOrigin.turnID == "" || turn.QuoteResult || turn.Readout != "" || turn.Opening != "" ||
			turn.resumePoint != nil || turn.combined != nil || turn.waitingAnswerFor != nil {
			return ""
		}
		return e.repeatPriceReply(turn)
	}
	if reply := e.splitLimitReply(turn); reply != "" {
		return reply
	}
	if reply := e.quotedLimitReply(turn.Transcript); reply != "" {
		return reply
	}
	if reply := e.interruptedComparison(turn); reply != "" {
		turn.resumedReadout = true
		return reply
	}
	if reply := e.interruptedReadout(turn); reply != "" {
		turn.resumedReadout = true
		return reply
	}
	if e.waitingDuringQuote(turn) {
		turn.ackOnly = true
		return "好。"
	}
	if reply := e.pendingQuoteDirection(turn); reply != "" {
		turn.ackOnly = true
		return reply
	}
	if reply := e.deductibleReply(turn); reply != "" {
		return reply
	}
	// The result callback owns the price. Even a barge-in asking for
	// that same total must not generate another one from chat history.
	if reply := e.repeatPriceReply(turn); reply != "" {
		return reply
	}
	if turn.interruption != nil && !turn.separateRecovery {
		return ""
	}
	// A result may become ready during speculative generation. Never
	// reopen the draft to answer a wait-only request.
	if id := e.quoteWaitTask(turn.Transcript); id != "" && e.tools.tasks[id] == nil {
		turn.ackOnly = true
		return "核算结果到了。"
	}
	if reply := e.quoteStatusReply(turn); reply != "" {
		turn.ackOnly = true
		return reply
	}
	// A short, unclear status follow-up is not authority to reconstruct
	// prices from history. The comparison can finish between speculation
	// and playback, so leave both its announcement and totals to the callback.
	if !turn.QuoteResult && turn.Readout == "" && turn.resumePoint == nil && turn.combined == nil &&
		turn.waitingAnswerFor == nil && turn.waitingTask == "" && e.unclearComparisonStatus(turn) &&
		comparisonDeliveryTail.MatchString(NormalizePhrase(turn.Transcript)) {
		turn.ackOnly = true
		return "结果我在电话里跟您说。"
	}
	if turn.interruption != nil {
		return ""
	}
	ts := e.tools
	t := ts.lastResult
	if t == nil || t.Tool.Name != "quote_total" || t.Cancelled() || len(ts.tasks) > 0 || len(ts.deliveries) > 0 {
		return ""
	}
	if ts.quoteRevision != nil {
		return ""
	}
	memory, version := e.memorySnapshot()
	if t.Request.MemoryVersion != version && !quoteResultMatchesMemory(t, memory) {
		return ""
	}
	if reply := e.riderInfoReply(turn); reply != "" {
		return reply
	}
	// Catalog information is independent of which price finished playing.
	// Anything relying on the actual figures still requires full playback.
	if ts.lastResultCut || !ts.lastResultComplete {
		return ""
	}
	if reply := e.comparedTierTotalReply(turn); reply != "" {
		return reply
	}
	return linePriceReply(t.Result.Output, turn.Transcript)
}
