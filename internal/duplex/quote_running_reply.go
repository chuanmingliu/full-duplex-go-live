package duplex

import (
	"encoding/json"
	"regexp"
	"strings"
	"time"
)

// This classifies speech after a successful dispatch. It never authorizes
// pricing. The ordinary consent and revision checks run before submission.
var onlyConfirming = regexp.MustCompile(`^(?:嗯|那|好|对|好的|行|可以|就)*(?:没有(?:别的|其他)?(?:要)?(?:调整|改动|改的)?了?|不用(?:再)?(?:改|调整)了?|其他(?:都)?不变|确认|这样|按(?:这个|刚才的?|原来|上面|[0-9一二两三四五六七八九十百千]+万)(?:方案)?)(?:就(?:这个)?|按(?:这个|刚才的?|[0-9一二两三四五六七八九十百千]+万)(?:方案)?|麻烦|请|重新|再|直接|给我|帮我|算|报|一下|个|总价|报价|保费|吧|就行)*$`)

// This is a description of an existing task, never a pricing trigger.
var defaultQuoteOnly = regexp.MustCompile(`^(?:我确认一下|我再确认一下)?(?:好(?:的|吧|嘞)?|嗯|那|行|先|请|就|帮我|给我|麻烦|你|您)*(?:按|用)(?:这个|这份)?(?:默认|原来|当前|基础|认)方案(?:(?:帮我|给我|先|直接)?(?:报|算|查)(?:一下|下|个)?(?:总价|保费|价格|价))?(?:吧|啊)?$`)

// Most prefetched results are immediate. Give them priority, then recheck
// the task after the timer before committing any speech. Configured scripts,
// mixed requests and model-generated explanations keep their normal grace.
func (e *Engine) quoteAckGrace(p *pendingResponse) time.Duration {
	if e.runningQuoteReply(p) != "" {
		return 80 * time.Millisecond
	}
	return ackGrace
}

func (e *Engine) runningQuoteReply(p *pendingResponse) string {
	if !p.generatedAck || p.scripted != "" || p.turn == nil || len(p.calls) != 1 ||
		p.calls[0].Name != "quote_total" || !e.confirmsQuoteRevisions() ||
		e.waitingAnswer != nil || e.obligations.pending() {
		return ""
	}
	t, ts := p.turn, e.tools
	task := ts.tasks[p.scriptedTask]
	if task == nil || task.Cancelled() || task.ID != ts.quoteTaskID ||
		ts.quoteTaskRevision != ts.quoteRevisionSerial || ts.quoteRevision != nil ||
		ts.origins[task.ID].turnID != t.ID || len(ts.unresolvedQuoteRequests) > 0 ||
		t.interruption != nil || t.separateRecovery || t.Dead() || t.Transcript == "" {
		return ""
	}
	_, version := e.memorySnapshot()
	if task.Request.MemoryVersion != version || task.Request.QuotePlanVersion != e.quotePlanVersion("quote_total") {
		return ""
	}
	t.mu.Lock()
	spoke := strings.TrimSpace(t.Response) != ""
	t.mu.Unlock()
	if spoke {
		return ""
	}
	text := NormalizePhrase(t.Transcript)
	if checkoutQuestion(text) && !explanationCue.MatchString(text) {
		f := newPhoneReply(true, t.Transcript)
		f.readHistory(e.history)
		return f.fallback(t.Transcript)
	}
	// A clean first price request needs neither a second interpretation nor
	// an extra wait reminder. Retain configured scripts and the ready-result
	// handoff, and never describe an unconfirmed revision as running.
	if !e.hasQuotedSelection() && p.calls[0].Arguments == "{}" &&
		(initialPriceRequest.MatchString(text) || defaultQuoteOnly.MatchString(text)) {
		return "我正在核算这份方案的总保费。"
	}
	if !confirmedQuoteCall(p.calls[0]) || !onlyConfirming.MatchString(text) || strings.ContainsAny(t.Transcript, "?？") {
		return ""
	}
	var args struct {
		Configs []map[string]any
		Config  map[string]any
	}
	if json.Unmarshal(task.Request.Arguments, &args) != nil {
		return ""
	}
	switch {
	case len(args.Configs) > 1:
		return "我在分别核算这几档的保费。"
	case len(args.Config) > 1:
		return "我把刚才确认的几项一起算进去。"
	case len(args.Config) == 1:
		return "我在按调整后的方案重新核价。"
	}
	return ""
}

// A caller closing an already delivered quote has no unanswered request.
// A new calculation, explanation or outstanding draft must retain its owner.
var noMoreChanges = regexp.MustCompile(`^(?:好|好的|嗯|那|就|行)*(?:没有(?:其他|别的)?(?:要)?(?:调整|改动|改的)|不(?:用)?(?:再)?(?:改|调整))了?$`)

func (e *Engine) closedQuoteAck(t *Turn, request string) bool {
	if !e.quoteConversation() || t.Transcript == "" || t.QuoteResult || t.resumePoint != nil ||
		t.interruption != nil || strings.ContainsAny(request, "?？") {
		return false
	}
	ts := e.tools
	return ts.lastResult != nil && ts.lastResult.Tool.Name == "quote_total" && ts.lastResultComplete &&
		!ts.lastResultCut && ts.quoteRevision == nil && len(ts.unresolvedQuoteRequests) == 0 &&
		len(ts.tasks) == 0 && len(ts.deliveries) == 0 && noMoreChanges.MatchString(NormalizePhrase(request))
}
