package duplex

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/chuanmingliu/golive/internal/live"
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

// A self-contained instruction names both the saved plan and the price
// action. Only that form can follow a standalone purchase procedure.
// A bare "多少钱" might refer to a fee mentioned in those instructions.
var savedPriceAction = regexp.MustCompile(`^(?:` + priceAcknowledgment + `|那|先|请|就|帮我|给我|麻烦|你|您)*(?:按|用)(?:这个|这份)?默认方案(?:帮我|给我|先|直接)?(?:报|算|查)(?:一下|下|个)?(?:总价|保费|价格|价)(?:吧|啊)?$`)

// ASR may end the caller's choice or the beginning of an instruction
// before the actual price question. Neither fragment authorizes pricing.
// Admit these as prior context only for a self-contained default request.
var savedPlanLead = regexp.MustCompile(`^(?:那|好(?:的)?|就|请|先|帮我|给我)*(?:(?:按|用)(?:这个|这份)?默认方案)?(?:那?(?:你|您)?先?把)?$`)

func (e *Engine) canQuoteDefault(text string) bool {
	request := NormalizePhrase(text)
	question := initialPriceRequest.MatchString(request)
	explicit := savedPriceAction.MatchString(request) || (question && strings.Contains(request, "默认方案"))
	if !explicit && !question {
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
	eligiblePrior := func(s string) bool {
		s = NormalizePhrase(s)
		return initialQuoteContext.MatchString(s) || (explicit &&
			(savedPlanLead.MatchString(s) || (plainCheckout.MatchString(s) && checkoutQuestion(s))))
	}
	// ASR may split “三者险，多少钱” across two caller turns. The first
	// part may still be awaiting a response and absent from history.
	if last := e.lastCommitted; last != nil && !e.recordedUser[last.ID] && !eligiblePrior(last.Transcript) {
		return false
	}
	for _, m := range e.history {
		if m.Role == provider.RoleUser && !eligiblePrior(m.Content) {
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

// A first price request answers an invitation and fulfills an offer to
// calculate the price. Replaying either can produce a second request to wait.
// Require a pure acknowledgment and match the whole remaining response.
var quoteInvitation = regexp.MustCompile(`^(?:嗯|好|好的|那)*(?:您|你)?(?:还)?(?:有(?:什么|哪儿|哪些|哪里|哪方面)(?:其他|别的)?想(?:了解|问|知道)的?|想(?:了解|问)(?:什么|哪些|哪方面)|有(?:什么|别的|其他)问题)(?:吗|呢)?$`)
var quoteOffer = regexp.MustCompile(`^(?:嗯|好(?:的|嘞)?|行|那)*(?:咱们|我们|我)?(?:这就|先)?(?:(?:给|帮)[您你])?(?:看看|(?:看|算|查|核算)(?:一下|下|个)?)(?:这份|这个)?(?:报价|保费|价格|总价)(?:吧|啊|哈)?$`)
var quoteAcknowledged = regexp.MustCompile(`^(?:` + priceAcknowledgment + `)+$`)

func (e *Engine) consumePriceInvitation(turn *Turn) {
	cp := turn.interruption
	if cp == nil || !quoteAcknowledged.MatchString(NormalizePhrase(cp.Request)) || e.obligations.ownsRetry(cp) {
		return
	}
	remaining := NormalizePhrase(cp.Segment + cp.Draft)
	if !quoteInvitation.MatchString(remaining) && !quoteOffer.MatchString(remaining) {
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

// A repair can be split just after "I understand". Retire only a single
// answered duration question, and only on explicit acceptance. A filler,
// an estimate in a draft or a second part to the question is not enough.
var durationQuestion = regexp.MustCompile(`^(?:请问)?(?:这份|这个|那)?(?:车险|保险|保障|保单|方案)?(?:是|一般|能|可以)?保?(?:多久|多少天|多少年|几天|几年|几个月)[啊呢呀]?$`)
var durationStatement = regexp.MustCompile(`^(?:这份|这个)?(?:车险|保险|保障|保单|方案)?(?:期限|期间|保障期)?(?:都|一般)?(?:是|为|保|保障)?[零一二两三四五六七八九十百千0-9]+(?:天|个月|年)(?:期)?的?[哈啊哦]?$`)
var acceptsAnswer = regexp.MustCompile(`^(?:嗯|哦|好|好的)*我?(?:知道|明白|懂)了?[啊呀啦哦]?`)

func acceptedDuration(cp *live.InterruptionContext, current string) bool {
	if cp.Completed == "" || !durationQuestion.MatchString(NormalizePhrase(cp.Request)) {
		return false
	}
	ack := acceptsAnswer.FindString(current)
	if ack == "" || (ack != current && !initialPriceRequest.MatchString(current[len(ack):])) {
		return false
	}
	return durationStatement.MatchString(NormalizePhrase(cp.Completed))
}
