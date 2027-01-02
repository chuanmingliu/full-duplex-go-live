package duplex

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// This classifies speech after a successful dispatch. It never authorizes
// pricing. The ordinary consent and revision checks run before submission.
var onlyConfirming = regexp.MustCompile(`^(?:嗯|那|好|对|好的|行|可以|就)*(?:没有(?:别的|其他)?(?:要)?(?:调整|改动|改的)?了?|不用(?:再)?(?:改|调整)了?|其他(?:都)?不变|确认|这样|按(?:这个|刚才的?|原来|上面|[0-9一二两三四五六七八九十百千]+万)(?:方案)?)(?:就(?:这个)?|按(?:这个|刚才的?|[0-9一二两三四五六七八九十百千]+万)(?:方案)?|麻烦|请|重新|再|直接|给我|帮我|算|报|一下|个|总价|报价|保费|吧|就行)*$`)

// ASR can finalize the edits and the request for a new total separately.
// This tail qualifies for short speech only after a confirmed submission.
var repriceOnly = regexp.MustCompile(`^(?:那|然后)?(?:请|麻烦)?(?:给我|帮我)?重新(?:报|算)(?:一下|下|个)?(?:总价|价|总保费|保费|价格)(?:吧)?$`)

// A short imperative on a confirmed, running task is an instruction to
// quote. Never use these words as authorization to submit the task itself.
var reportPriceOnly = regexp.MustCompile(`^(?:嗯|好|好的|那|行|可以)*(?:请|麻烦)?(?:您|你)?(?:就|直接|再)?(?:帮我|给我)?(?:报|算)(?:一下|下|个)?(?:总价|价格|价|保费)?(?:吧|就行|一下吧)$`)

// This is a description of an existing task, never a pricing trigger.
var defaultQuoteOnly = regexp.MustCompile(`^(?:我确认一下|我再确认一下)?(?:好(?:的|吧|嘞)?|嗯|那|行|先|请|就|帮我|给我|麻烦|你|您)*(?:按|用)(?:这个|这份)?(?:默认|原来|当前|基础|认)方案(?:(?:帮我|给我|先|直接)?(?:报|算|查)(?:一下|下|个)?(?:总价|保费|价格|价))?(?:吧|啊)?$`)

const (
	initialPriceReceipt  = "我正在核算这份方案的总保费。"
	singleEditReceipt    = "我在按调整后的方案重新核价。"
	singleVariantReceipt = "我在核算这个方案的保费。"
	comparisonReceipt    = "我在分别核算这几档的保费。"
	multipleEditReceipt  = "我把刚才确认的几项一起算进去。"
)

// A caller can count the current plan alongside the submitted alternatives.
// Match the number against the distinct, priced limits in the task snapshot.
// This is only used to describe a comparison already in progress.
var countedComparison = regexp.MustCompile(`^(?:(?:没有(?:其他|别的)(?:要)?(?:调整|改动)了?|其他都?不变)?(?:那|就)?|(?:其他|别的)(?:调整|改动)就)(?:请|麻烦)?(?:帮我|给我)?(?:把|按)?这([2-9二两三四五六七八九])(?:个保额|档保额|档|个档位)(?:对比|比较|比)(?:一下|下|一比)?(?:吧)?$`)

func (e *Engine) matchesRunningComparison(p *pendingResponse, text string, configs []map[string]any) bool {
	m := countedComparison.FindStringSubmatch(text)
	ts := e.tools
	if m == nil || !p.server || p.turn.questionPrefix != "" || ts.confirmedRevision == "" ||
		ts.quoteTaskSingleRevision || ts.quoteBaseDefault || ts.latest["quote_total"] != p.scriptedTask {
		return false
	}
	task := ts.tasks[p.scriptedTask]
	if task == nil || task.Tool.Name != "quote_total" || task.Request.QuoteBaseDefault ||
		task.Request.CallID == "" || task.Request.CallID != p.calls[0].ID {
		return false
	}
	var confirm map[string]string
	var scope map[string]json.RawMessage
	if json.Unmarshal([]byte(p.calls[0].Arguments), &confirm) != nil || len(confirm) != 2 ||
		confirm["revision_id"] != ts.confirmedRevision || json.Unmarshal(task.Request.Arguments, &scope) != nil ||
		len(scope) != 1 || scope["configs"] == nil {
		return false
	}
	options := e.liabilityOptions()
	var memory struct{ Quote map[string]any }
	if !liabilityOnlyComparison(configs, options) || json.Unmarshal(task.Request.Memory, &memory) != nil {
		return false
	}
	base, _ := memory.Quote["三者险"].(string)
	if base == "" || !slices.Contains(options, base) {
		return false
	}
	n := len(configs) + 1
	for _, config := range configs {
		if config["三者险"] == base {
			n--
			break
		}
	}
	return n <= 9 && (m[1] == strconv.Itoa(n) || m[1] == string([]rune("零一二三四五六七八九")[n]) || (n == 2 && m[1] == "两"))
}

// Most prefetched results are immediate. Give them priority, then recheck
// the task after the timer before committing any speech. Configured scripts,
// mixed requests and model-generated explanations keep their normal grace.
func (e *Engine) quoteAckGrace(p *pendingResponse) time.Duration {
	reply := e.runningQuoteReply(p)
	if reply == "" {
		return ackGrace
	}
	const grace = 80 * time.Millisecond
	start := p.turn.synthesisOrigin()
	if !fixedQuoteReceipt(reply) || start.IsZero() {
		return grace
	}
	if e.opts.Cfg.Duplex.PhraseCache {
		if _, hit := Phrases().Get(e.phraseKey(reply)); hit {
			return grace
		}
	}
	return coldReceiptGrace(time.Since(start))
}

// Only a submitted task with a fixed, uncached receipt can take this path.
// Reserve 300 ms for synthesis. Keep at least one audio frame for an
// immediate cache hit. sayAck still checks readiness and floor ownership.
// The actual quote task, VAD endpoint and latency origin never change.
func coldReceiptGrace(elapsed time.Duration) time.Duration {
	const target = 1200 * time.Millisecond
	const synthesis = 300 * time.Millisecond
	return max(20*time.Millisecond, min(80*time.Millisecond, target-synthesis-elapsed))
}

// When an edit interrupts another answer, a brief receipt for a confirmed
// submission belongs to this caller turn. Leave the older checkpoint in the
// queue and resume it during pricing. Never promote an unconfirmed edit,
// a scripted reminder, or a follow-up that also asks a question.
func (e *Engine) currentQuoteReceipt(p *pendingResponse) bool {
	if !p.server || !p.asyncSubmitted || !p.generatedAck || p.scripted != "" ||
		p.turn == nil || p.turn.questionPrefix != "" || !p.turn.Committed() ||
		!e.tracker.IsCurrent(p.turn) || len(p.calls) != 1 ||
		p.calls[0].Name != "quote_total" || !confirmedQuoteCall(p.calls[0]) ||
		e.tools == nil || e.tools.confirmedRevision == "" || p.scriptedTask == "" ||
		e.tools.latest["quote_total"] != p.scriptedTask {
		return false
	}
	task := e.tools.tasks[p.scriptedTask]
	if task == nil || task.Request.CallID == "" || task.Request.CallID != p.calls[0].ID {
		return false
	}
	var confirm map[string]string
	return json.Unmarshal([]byte(p.calls[0].Arguments), &confirm) == nil && len(confirm) == 2 &&
		confirm["revision_id"] == e.tools.confirmedRevision && !checkoutQuestion(NormalizePhrase(p.turn.Transcript))
}

func (e *Engine) runningQuoteReply(p *pendingResponse) string {
	if !p.generatedAck || p.scripted != "" || p.turn == nil || len(p.calls) != 1 ||
		p.calls[0].Name != "quote_total" || !e.confirmsQuoteRevisions() ||
		e.waitingAnswer != nil {
		return ""
	}
	t, ts := p.turn, e.tools
	task := ts.tasks[p.scriptedTask]
	if task == nil || task.Cancelled() || task.ID != ts.quoteTaskID ||
		ts.quoteTaskRevision != ts.quoteRevisionSerial || ts.quoteRevision != nil ||
		ts.origins[task.ID].turnID != t.ID || len(ts.unresolvedQuoteRequests) > 0 ||
		t.Dead() || t.Transcript == "" {
		return ""
	}
	if (t.interruption != nil || t.separateRecovery || e.obligations.pending()) &&
		!e.currentQuoteReceipt(p) {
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
		return initialPriceReceipt
	}
	if !confirmedQuoteCall(p.calls[0]) || strings.ContainsAny(t.Transcript, "?？") ||
		t.resumePoint != nil || t.combined != nil || t.waitingAnswerFor != nil || t.waitingTask != "" {
		return ""
	}
	var args struct {
		Configs []map[string]any
		Config  map[string]any
	}
	if json.Unmarshal(task.Request.Arguments, &args) != nil {
		return ""
	}
	if !(onlyConfirming.MatchString(text) || repriceOnly.MatchString(text) || reportPriceOnly.MatchString(text) ||
		text == "就这个" || e.matchesRunningComparison(p, text, args.Configs)) {
		return ""
	}
	switch {
	case len(args.Configs) > 1:
		return comparisonReceipt
	case len(args.Configs) == 1 && len(args.Configs[0]) > 0 && len(args.Config) == 0:
		return singleVariantReceipt
	case len(args.Config) > 1:
		return multipleEditReceipt
	case len(args.Config) == 1:
		return singleEditReceipt
	}
	return ""
}

// A second ASR final may repeat confirmation while the first submission
// is already pricing the comparison. Only acknowledge an exact duplicate
// receipt for the live task. The caller's words never authorize a change.
func (e *Engine) confirmedComparisonStatus(p *pendingResponse) string {
	if !p.server || p.generatedAck || p.scripted != "" || p.scriptedTask != "" ||
		p.turn == nil || len(p.calls) != 1 || p.calls[0].Name != "quote_total" ||
		!e.confirmsQuoteRevisions() || e.obligations.pending() || e.waitingAnswer != nil {
		return ""
	}
	t, ts := p.turn, e.tools
	if strings.TrimRight(strings.TrimSpace(t.Transcript), "。！!.") != "就这个" ||
		t.interruption != nil || t.separateRecovery || t.questionPrefix != "" || t.Scripted || t.Dead() ||
		t.waitingTask != "" || t.waitingAnswerFor != nil || t.resumePoint != nil || t.combined != nil ||
		ts.quoteRevision != nil || len(ts.unresolvedQuoteRequests) > 0 || ts.confirmedRevision == "" ||
		ts.quoteTaskRevision != ts.quoteRevisionSerial || ts.quoteTaskSingleRevision {
		return ""
	}
	t.mu.Lock()
	started := strings.TrimSpace(t.Response) != ""
	t.mu.Unlock()
	call := p.calls[0]
	var confirm map[string]string
	if started || json.Unmarshal([]byte(call.Arguments), &confirm) != nil || len(confirm) != 2 ||
		confirm["revision_action"] != "confirm" || confirm["revision_id"] != ts.confirmedRevision ||
		p.outputs[call.ID] != revisionReply("already_confirmed", "该调整已提交，不要重复计算。等待其结果或回答新的问题。", nil) {
		return ""
	}
	task := ts.tasks[ts.quoteTaskID]
	if task == nil || task.Cancelled() || task.Tool.Name != "quote_total" || task.ID != ts.latest["quote_total"] ||
		ts.origins[task.ID].turnID == "" || ts.origins[task.ID].turnID == t.ID {
		return ""
	}
	_, version := e.memorySnapshot()
	var args struct {
		Configs []map[string]any
		Config  map[string]any
	}
	if task.Request.MemoryVersion != version || task.Request.QuotePlanVersion != e.quotePlanVersion("quote_total") ||
		json.Unmarshal(task.Request.Arguments, &args) != nil || len(args.Config) != 0 {
		return ""
	}
	// A comparison may submit only the alternative and retain its base in
	// memory. The duplicate confirmation has an exact live receipt above.
	// Describe just the running task, without inferring a selection.
	if len(args.Configs) == 1 && len(args.Configs[0]) == 1 {
		tier, _ := args.Configs[0]["三者险"].(string)
		if tier != "" && slices.Contains(e.liabilityOptions(), tier) {
			return singleVariantReceipt
		}
	}
	if a, _ := liabilityComparisonPair(args.Configs, e.liabilityOptions()); a != "" {
		return "两档保费都在核算。"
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

// A model may speak a progress update in the same turn as its tool call.
// Do not ask it for another acknowledgment after that update played. A
// second model reply could ask a new question and stall a ready result.
// Use a narrow allowlist for stand-alone instructions. A separate question,
// a change with unresolved scope or a configured script keeps its own path.
var simplePriceInstruction = regexp.MustCompile(`^(?:请|帮我|给我|麻烦|你|您|先)*(?:修改|调整|更新|重新|再)?(?:报价|报个价|计算保费|算一下保费|核算保费)(?:一下|吧)?$`)
var announcedCalculation = regexp.MustCompile(`^(?:好的?|嗯|行)?我(?:正?在|现在|马上|先)?(?:按(?:照)?(?:这个|这份|刚才的?|原来的?|修改后的?|调整后的?)方案)?(?:帮您|为您|给您)?(?:重新)?(?:计算|核算|算一下|报价|核价)(?:一下)?(?:总?保费|价格|总价)?[。.!！]$`)

func (e *Engine) submissionAlreadyAnnounced(p *pendingResponse) bool {
	t := p.turn
	if !e.opts.Cfg.Duplex.InterruptionRecovery || !p.server || !p.asyncSubmitted || !p.generatedAck || p.scripted != "" ||
		t == nil || t.Scripted || !t.Committed() || !e.tracker.IsCurrent(t) || t.questionPrefix != "" ||
		len(p.calls) != 1 || p.calls[0].Name != "quote_total" || t.interruption != nil || t.separateRecovery ||
		e.waitingAnswer != nil || e.tools == nil || e.tools.quoteRevision != nil || len(e.tools.unresolvedQuoteRequests) != 0 {
		return false
	}
	task := e.tools.tasks[p.scriptedTask]
	if task == nil || task.Request.CallID == "" || task.Request.CallID != p.calls[0].ID ||
		!t.Timings().CompletedNaturally || strings.ContainsAny(t.Transcript, "?？") {
		return false
	}
	input := NormalizePhrase(t.Transcript)
	if !simplePriceInstruction.MatchString(input) && !repriceOnly.MatchString(input) && !defaultQuoteOnly.MatchString(input) {
		return false
	}
	t.mu.Lock()
	spoken := strings.TrimSpace(strings.TrimPrefix(t.Spoken, t.Opened))
	t.mu.Unlock()
	return announcedCalculation.MatchString(spoken)
}
