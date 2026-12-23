package duplex

import (
	"encoding/json"
	"regexp"

	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/chuanmingliu/golive/internal/tools"
)

// An acknowledgment can arrive alone or prefix the corrected request.
// Match the same short phrases in both places and at an interrupted invitation.
const priceAcknowledgment = `(?:嗯|哦|好(?:的)?|我?(?:知道|明白|懂)了?)[啊呀啦哦]?`

// Accept complete, final price requests only. A repair such as “我说多少钱”
// can follow a misheard duration. Never turn “多少天” itself into a quote.
var initialPriceRequest = regexp.MustCompile(`^(?:` + priceAcknowledgment + `|那|请问(?:一下)?)*(?:我(?:是)?(?:说|问)(?:的)?(?:是)?|我想问(?:一下)?|你|您)?(?:默认(?:方案)?|车险|保险)?(?:一年|一共|总共)?(?:(?:的)?(?:报价|总价|总保费|保费|价格)(?:是)?多少(?:钱)?|(?:要|是)?多少钱)[呀呢啊嘛]?$`)

// A short price question after a specific item, change, or unrelated topic
// needs contextual interpretation. Limit the shortcut to the opening exchange.
var initialQuoteContext = regexp.MustCompile(`^(?:` + priceAcknowledgment + `|喂|你好|您好|你是(?:谁|哪位)?|你说|是?保?(?:多少天|多久)|默认方案|车险|保险)*$`)

func (e *Engine) canQuoteDefault(text string) bool {
	if !initialPriceRequest.MatchString(NormalizePhrase(text)) {
		return false
	}
	ts := e.tools
	if ts == nil || ts.quoteBrief == nil || e.hasQuotedSelection() || e.pendingQuoteID() != "" {
		return false
	}
	if ts.quoteRevision != nil || len(ts.unresolvedQuoteRequests) != 0 || ts.quoteBaseDefault ||
		len(e.requestedLiability.tiers) > 0 || e.requestedLiability.restricted {
		return false
	}
	// ASR may split “三者险，多少钱” across two caller turns. The first
	// part may still be awaiting a response and absent from history.
	if last := e.lastCommitted; last != nil && !e.recordedUser[last.ID] && !initialQuoteContext.MatchString(NormalizePhrase(last.Transcript)) {
		return false
	}
	for _, m := range e.history {
		if m.Role == provider.RoleUser && !initialQuoteContext.MatchString(NormalizePhrase(m.Content)) {
			return false
		}
	}
	// An empty tool call inherits any existing selection from memory. Never
	// recast such a selection as the saved default or bypass a missing plan.
	raw, _ := e.memorySnapshot()
	var memory struct {
		Plan  string         `json:"quote_plan"`
		Quote map[string]any `json:"quote"`
	}
	if len(raw) > 0 && (json.Unmarshal(raw, &memory) != nil || len(memory.Quote) > 0) {
		return false
	}
	brief, ok := ts.quoteBrief.ForPlan(memory.Plan)
	if !ok {
		return false
	}
	for _, v := range brief.Default {
		if tools.QuoteSelected(v) {
			return true
		}
	}
	return false
}

// A price question answers a generic "anything else?" cut off mid-sentence.
// Only retire that invitation, never another answer or an existing retry.
var quoteInvitation = regexp.MustCompile(`^(?:嗯|好|好的|那)*(?:您|你)?(?:还)?(?:有(?:什么|哪儿|哪些|哪里|哪方面)(?:其他|别的)?想(?:了解|问|知道)的?|想(?:了解|问)(?:什么|哪些|哪方面)|有(?:什么|别的|其他)问题)(?:吗|呢)?$`)
var quoteAcknowledged = regexp.MustCompile(`^(?:` + priceAcknowledgment + `)+$`)

func (e *Engine) consumePriceInvitation(turn *Turn) {
	cp := turn.interruption
	if cp == nil || !quoteAcknowledged.MatchString(NormalizePhrase(cp.Request)) ||
		!quoteInvitation.MatchString(NormalizePhrase(cp.Segment+cp.Draft)) || e.obligations.ownsRetry(cp) {
		return
	}
	if e.pendingInterruption == cp {
		e.pendingInterruption = nil
	}
	if e.hold != nil && e.hold.interruption == cp {
		e.hold.interruption = nil
	}
	turn.interruption = nil
}
