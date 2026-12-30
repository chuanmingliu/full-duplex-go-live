package duplex

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
)

// Use only explicit requests to compare two limits. Additional clauses (a
// coverage question, exception, or another edit) still need the model.
var twoLimitComparison = regexp.MustCompile(
	"^(?:嗯|那|好|再|先|请|帮我|给我|我想|我要|你|麻烦|把)*(?:比较|对比|比|算|看)(?:一下|下|一比|一算|一看)?(?:三者险?)(?:保额)?" +
		"([0-9一二两三四五六七八九十百]+万)(?:和|跟|与|还有|以及)([0-9一二两三四五六七八九十百]+万)" +
		"(?:这两档|两档)?(?:的)?(?:保费|价格|差价|差多少|差多少钱|分别多少钱)?(?:吧|其他不变|其他保障不变)*$")

// These are readback forms only. The matching, validated stage below
// supplies both the options and the precise scope of the change.
var revisedPair = regexp.MustCompile(`^(?:没有其他调整了?|其他都?不变)?(?:就)?按([0-9一二两三四五六七八九十百]+万)(?:和|跟|与)([0-9一二两三四五六七八九十百]+万)(?:这)?两档(?:分别)?(?:报|算)(?:个|一下)?(?:总价|价格|价)?(?:吧)?$`)
var oneSharedRider = regexp.MustCompile(`^(?:那|请|帮我|我想|把)*(?:医保外用药|三者的?医保外用药)(?:责任险)?(?:我想|就)?(?:按|用|选)共享保额加上(?:吧)?$`)

// A conditional request may already have been staged. Describe the
// proposed option without treating it as a decision or submitting it.
var proposedLimit = regexp.MustCompile(`^(?:那)?三者险?如果(?:改成|换成|调到)(` + unambiguousLimit + `)[。 ]*$`)

// An extra hypothetical is not a selection. Require the entire request
// and match the amount to both the active topic and staged variant below.
var extraLimitRequest = regexp.MustCompile(`^(?:那|请)?(?:三者险?)?(` + unambiguousLimit + `)(?:的|这档|那档)?也(?:帮我|给我)?[ ]*[，,]?[ ]*算(?:一下|下)(?:[，, ]*其他(?:保障)?都?不变)?(?:吧)?[。！! ]*$`)

// A request to add all three shared riders can include a request to reprice.
// Neither clause authorizes bypassing the existing confirmation step.
var sharedMedicalRequest = regexp.MustCompile(`^(?:那|请|麻烦|帮我)*(?:这|那)?(?:三|3)[项类](?:医保外用药)?(?:都|全部)?(?:按|选|用)共享保额(?:加上|加进去)?(?:(?:然后|再)?(?:重新)?报(?:一下|个)?(?:总价|价|价格))?(?:吧)?$`)

func (e *Engine) quotePromptReply(p *pendingResponse) string {
	if e.waitingAnswer != nil {
		return ""
	}
	if reply := e.confirmedComparisonStatus(p); reply != "" {
		return reply
	}
	return e.validatedQuotePrompt(p)
}

// This is a readback of a successful stage, never a confirmation or a quote.
// Match the actual tool receipt against current state, including its note:
// some clarification results have the same status but a different instruction.
func (e *Engine) validatedQuotePrompt(p *pendingResponse) string {
	if !e.confirmsQuoteRevisions() || p.turn == nil || len(p.calls) != 1 || p.calls[0].Name != "quote_total" ||
		p.generatedAck || p.scripted != "" || e.obligations.pending() {
		return ""
	}
	t, rev := p.turn, e.tools.quoteRevision
	if rev == nil || rev.TurnID != t.ID || rev.NeedsMedical || len(e.tools.unresolvedQuoteRequests) != 0 ||
		t.Transcript == "" || t.resumePoint != nil || t.combined != nil ||
		t.waitingAnswerFor != nil || t.waitingTask != "" || t.Dead() {
		return ""
	}
	t.mu.Lock()
	started, spoken, played := strings.TrimSpace(t.Response), t.Spoken, t.completedNaturally
	t.mu.Unlock()
	if p.outputs[p.calls[0].ID] != revisionReply("awaiting_confirmation", quoteRevisionSaved, rev) {
		return ""
	}
	memory, _ := e.memorySnapshot()
	if !e.quoteRevisionCurrent(rev, memory) {
		return ""
	}
	catalog := e.quoteSchema().Options
	options := catalog["三者险"]
	question := "还有其他保障要调整吗？"
	if e.tools.quoteRevisionSerial%2 == 0 {
		question = "其他保障还需要改吗？"
	}
	if reply := e.stagedSplitReadback(t, rev); reply != "" {
		// The first turn may have echoed the edit while its receipt was
		// in flight. Only a pure echo still needs the confirmation question.
		if started != "" && !echoedSplitEdit(t, started, reply, rev) {
			return ""
		}
		// Only completed playback can take the place of this readback.
		// A generated or interrupted echo still needs the full proposal.
		if played && echoedSplitEdit(t, spoken, reply, rev) && splitEditEquivalent(splitEditBody(spoken), reply, t.interruption.Request, rev) {
			return question
		}
		return reply + question
	}
	if started != "" || t.separateRecovery || (rev.ResumeBreakdown || t.interruption != nil) && !e.pausedLimitProposal(t, rev) {
		return ""
	}
	if len(rev.Configs) == 0 && !strings.ContainsAny(t.Transcript, "?？") {
		if reply := stagedSharedReadback(NormalizePhrase(t.Transcript), rev.Config, catalog); reply != "" {
			return reply + question
		}
	}
	if len(rev.Config) == 1 && len(rev.Configs) == 0 {
		if m := proposedLimit.FindStringSubmatch(strings.TrimSpace(t.Transcript)); m != nil {
			limit := canonicalLiabilityAmount(m[1])
			if rev.Config["三者险"] == limit && slices.Contains(options, limit) {
				return "您想看看三者险改成" + limit + "的方案，" + question
			}
			return ""
		}
		limit := liabilityLimit(strings.Replace(t.Transcript, "换成", "改成", 1))
		if limit == "" {
			// Leave independent questions for the normal tool continuation.
			limit = standaloneComparisonChoice(t.Transcript)
			if !e.quotedLiabilityChoice(limit) {
				return ""
			}
		}
		if limit != "" && rev.Config["三者险"] == limit && slices.Contains(options, limit) {
			return "三者险按" + limit + "，" + question
		}
	}
	if len(rev.Config) == 0 && len(rev.Configs) == 1 && len(rev.Configs[0]) == 1 {
		tiers := e.requestedLiability.tiers
		if m := extraLimitRequest.FindStringSubmatch(strings.TrimSpace(t.Transcript)); m != nil && len(tiers) == 1 {
			limit := canonicalLiabilityAmount(m[1])
			if tiers[0] == limit && rev.Configs[0]["三者险"] == limit && slices.Contains(options, limit) {
				return "您想再看三者险" + limit + "的方案，" + question
			}
		}
	}
	if len(rev.Config) == 0 && len(rev.Configs) == 2 {
		if reply := e.extraLimitPair(t.Transcript, rev); reply != "" {
			return reply + question
		}
		m := twoLimitComparison.FindStringSubmatch(NormalizePhrase(t.Transcript))
		if m == nil && !strings.ContainsAny(t.Transcript, "?？") {
			m = revisedPair.FindStringSubmatch(NormalizePhrase(t.Transcript))
		}
		if m == nil {
			return ""
		}
		a, b := canonicalLiabilityAmount(m[1]), canonicalLiabilityAmount(m[2])
		if a == b || !slices.Contains(options, a) || !slices.Contains(options, b) {
			return ""
		}
		x, y := rev.Configs[0], rev.Configs[1]
		if len(x) == 1 && len(y) == 1 && ((x["三者险"] == a && y["三者险"] == b) || (x["三者险"] == b && y["三者险"] == a)) {
			return "三者险对比" + a + "和" + b + "两档，" + question
		}
	}
	return ""
}

// "Also price X" names just one new hypothetical. The other limit must
// be the previously selected one, proven by the unchanged stage snapshot,
// not a prior comparison, a model suggestion or the order of variants.
func (e *Engine) extraLimitPair(text string, rev *pendingQuoteRevision) string {
	m := extraLimitRequest.FindStringSubmatch(strings.TrimSpace(text))
	requested := e.requestedLiability
	if m == nil || requested.displaced || requested.restricted || len(requested.tiers) != 1 ||
		rev.ResumeBreakdown || len(rev.Config) != 0 || !e.hasQuotedSelection() {
		return ""
	}
	added := canonicalLiabilityAmount(m[1])
	if requested.tiers[0] != added {
		return ""
	}
	var previous struct{ Quote map[string]any }
	if json.Unmarshal(rev.Memory, &previous) != nil {
		return ""
	}
	base, _ := previous.Quote["三者险"].(string)
	a, b := liabilityComparisonPair(rev.Configs, e.liabilityOptions())
	if base != "" && ((base == a && added == b) || (base == b && added == a)) {
		return "三者险对比" + base + "和" + added + "两档，"
	}
	return ""
}

func liabilityComparisonPair(configs []map[string]any, options []string) (string, string) {
	if len(configs) != 2 || !liabilityOnlyComparison(configs, options) {
		return "", ""
	}
	return configs[0]["三者险"].(string), configs[1]["三者险"].(string)
}

// The ASR can split an edit from the request to reprice it. Only join
// a named edit to a pure pricing tail. The tool receipt and
// scheduler ownership are checked by the respective callers.
func (e *Engine) stagedSplitReadback(t *Turn, rev *pendingQuoteRevision) string {
	if t == nil || t.interruption == nil || t.Dead() || !e.confirmsQuoteRevisions() ||
		rev == nil || rev != e.tools.quoteRevision || rev.TurnID != t.ID || rev.NeedsMedical ||
		len(rev.Config) == 0 || len(rev.Configs) != 0 || len(e.tools.unresolvedQuoteRequests) != 0 {
		return ""
	}
	cp := t.interruption
	if cp.ItemID == "" || cp.ItemID == t.ID || cp.Request == "" ||
		strings.ContainsAny(cp.Request+cp.Completed+t.Transcript, "?？") || !repriceOnly.MatchString(NormalizePhrase(t.Transcript)) {
		return ""
	}
	memory, _ := e.memorySnapshot()
	if !e.quoteRevisionCurrent(rev, memory) {
		return ""
	}
	// An acknowledgment can end its own audio segment. A completed
	// substantive clause still belongs to the interrupted turn.
	if cp.Completed != "" && (cp.Segment == "" || splitEditBody(cp.Completed) != "") {
		return ""
	}
	reply := e.splitEditReadback(cp.Request, rev)
	if reply == "" {
		return ""
	}
	// A matching echo at the cut must not hide an unfinished explanation
	// or a second question in the generated tail. A draft is never playback.
	if cp.Draft != "" {
		text := splitAdjustmentQuestion.ReplaceAllString(strings.TrimSpace(cp.Segment+cp.Draft), "")
		if strings.ContainsAny(text, "?？") || !splitEditEquivalent(splitEditBody(text), reply, cp.Request, rev) {
			return ""
		}
	}
	if cp.Segment != "" {
		// A cut is not proof of playback. Accept only the beginning of
		// this specific, fully staged edit, never an unrelated partial.
		prefix := splitEditBody(cp.Segment)
		if len([]rune(prefix)) < 2 || strings.ContainsAny(cp.Segment, "?？") ||
			(!strings.HasPrefix(NormalizePhrase(reply), prefix) && !splitEditEquivalent(prefix, reply, cp.Request, rev)) {
			return ""
		}
	}
	return reply
}

func splitEditBody(text string) string {
	body := NormalizePhrase(text)
	for _, ack := range []string{"好的", "好嘞", "好", "嗯"} {
		if rest, ok := strings.CutPrefix(body, ack); ok {
			return rest
		}
	}
	return body
}

// The same three riders can be read by name or as a group. Require
// the exact verified scope: a grouped echo cannot cover an extra edit.
func splitEditEquivalent(body, reply, request string, rev *pendingQuoteRevision) bool {
	if edit, tail, ok := strings.Cut(body, "我给您"); ok && repriceOnly.MatchString(tail) {
		body = edit
	}
	if body == NormalizePhrase(reply) {
		return true
	}
	return len(rev.Config) == 3 && sharedMedicalRequest.MatchString(NormalizePhrase(request)) &&
		sharedRiderEcho(body)
}

func echoedSplitEdit(t *Turn, spoken, reply string, rev *pendingQuoteRevision) bool {
	if t.interruption.Segment == "" || strings.ContainsAny(spoken, "?？") {
		return false
	}
	body := splitEditBody(spoken)
	if splitEditEquivalent(body, reply, t.interruption.Request, rev) {
		return true
	}
	tail, ok := strings.CutPrefix(body, NormalizePhrase(t.interruption.Request))
	return ok && (tail == "" || repriceOnly.MatchString(strings.TrimPrefix(tail, "我给您")))
}

func (e *Engine) splitEditReadback(request string, rev *pendingQuoteRevision) string {
	options := e.quoteSchema().Options
	if reply := stagedSharedReadback(NormalizePhrase(request), rev.Config, options); reply != "" {
		return reply
	}
	amount := liabilityLimit(strings.Replace(request, "换成", "改成", 1))
	if amount != "" && len(rev.Config) == 1 && rev.Config["三者险"] == amount && slices.Contains(options["三者险"], amount) {
		return "三者险按" + amount + "，"
	}
	return namedLimitReadback(request, rev.Config, options)
}

var namedLimitEdit = regexp.MustCompile(`^(?:请|麻烦|那|帮我|给我|再|把)*([\p{Han}]+?)(?:的?保额)?(?:换成|改成|改为|调到|调成|调整到|提高到|降低到|按|选)([0-9一二两三四五六七八九十百千]+万|共享保额)(?:吧)?$`)
var namedLimitSeparator = regexp.MustCompile(`[，,、；;]|以及|和`)

// Each named edit must account for one distinct catalog entry and match
// its actual proposed value. Preserve spoken order. Never read the whole
// base selection, silently skip uncertain edits, or invent missing limits.
func namedLimitReadback(request string, config map[string]any, options map[string][]string) string {
	parts := namedLimitSeparator.Split(strings.TrimRight(strings.TrimSpace(request), "。！!"), -1)
	if len(parts) != len(config) {
		return ""
	}
	spoken := make([]string, 0, len(parts))
	seen := make(map[string]bool, len(parts))
	for _, part := range parts {
		match := namedLimitEdit.FindStringSubmatch(strings.TrimSpace(part))
		if match == nil {
			return ""
		}
		key, limit := match[1], match[2]
		if limit != "共享保额" {
			limit = normalizeRiderLimit(limit)
		}
		if seen[key] || limit == "" || config[key] != limit || !slices.Contains(options[key], limit) {
			return ""
		}
		seen[key] = true
		spoken = append(spoken, key+"按"+limit)
	}
	return strings.Join(spoken, "，") + "，"
}

// A proposal can interrupt its own quote. Keep the paused delivery and its
// recovery scope intact while asking for confirmation of just that proposal.
func (e *Engine) pausedLimitProposal(t *Turn, rev *pendingQuoteRevision) bool {
	d := e.currentQuoteDelivery()
	if d == nil || d.status != "paused" || d.task == nil || d.task != e.tools.lastResult || d.task.Cancelled() ||
		d.initialTurn == "" || d.initialTurn != e.tools.lastResultTurn ||
		(t.interruption != nil && t.interruption.ItemID != d.initialTurn) {
		return false
	}
	text := strings.TrimSpace(t.Transcript)
	if len(rev.Config) == 1 && len(rev.Configs) == 0 {
		return proposedLimit.MatchString(text)
	}
	if len(rev.Configs) == 2 {
		return e.extraLimitPair(text, rev) != ""
	}
	return !rev.ResumeBreakdown && len(rev.Config) == 0 && len(rev.Configs) == 1 &&
		len(rev.Configs[0]) == 1 && extraLimitRequest.MatchString(text)
}

// Bare amounts are meaningful only when they unambiguously refer to the
// preceding priced comparison and no new coverage topic displaced it.
func (e *Engine) quotedLiabilityChoice(limit string) bool {
	last := e.tools.lastResult
	if limit == "" || !slices.Contains(e.requestedLiability.tiers, limit) || last == nil || last.Tool.Name != "quote_total" || last.Cancelled() {
		return false
	}
	var quoted struct{ Configs []map[string]any }
	if json.Unmarshal(last.Request.Arguments, &quoted) != nil || len(quoted.Configs) == 0 {
		return false
	}
	if len(quoted.Configs) == 1 {
		ts := e.tools
		rev, d := ts.quoteRevision, ts.quoteDelivery
		if rev == nil || rev.comparisonSource != last || ts.quoteTaskID != last.ID || ts.quoteTaskRevision+1 != ts.quoteRevisionSerial ||
			d == nil || d.task != last || d.status != "paused" || !ts.lastResultComplete || ts.lastResultCut {
			return false
		}
	}
	matches := 0
	for _, option := range quoted.Configs {
		if option["三者险"] == limit {
			matches++
		}
	}
	return matches == 1
}

// A follow-up may itself finish the interrupted confirmation. Only retire
// that speech after natural playback, never the staged edit or its consent.
var confirmationReadback = regexp.MustCompile(`^(?:嗯|好|好的|那|您|这个)*(?:三者险?|第三者责任险)(?:保额)?(?:按|调到|调成|改到|改成|换成|改为|是|就按)([0-9一二两三四五六七八九十百千]+万)(?:其他保障不变|其他不变|其他保障保持不变)?(?:这样对吗|这样可以吗|对吗|可以吗|还有其他保障要调整吗|还有别的要调整吗|其他保障还需要改吗)$`)

func (e *Engine) settleSpokenConfirmation(t *Turn, spoken string) {
	cp := t.interruption
	if cp == nil || cp.Completed != "" || e.tools == nil || e.tools.quoteRevision == nil || len(e.obligations.stack) == 0 {
		return
	}
	r := e.tools.quoteRevision
	if len(r.Config) != 1 || len(r.Configs) > 0 || r.NeedsMedical || r.ResumeBreakdown {
		return
	}
	limit := liabilityLimit(cp.Request)
	if limit == "" || r.Config["三者险"] != limit {
		return
	}
	m := confirmationReadback.FindStringSubmatch(NormalizePhrase(spoken))
	if m == nil || canonicalLiabilityAmount(m[1]) != limit {
		return
	}
	q := &e.obligations
	for i, o := range q.stack {
		if o.owner == nil && o.checkpoint.ItemID == cp.ItemID && o.checkpoint.Revision == cp.Revision && o.checkpoint.Request == cp.Request {
			q.stack = append(q.stack[:i], q.stack[i+1:]...)
			e.log.Info("turn: confirmation already played", "turn", t.ID, "source", cp.ItemID)
			return
		}
	}
}

// Read only submitted changes. A prior comparison is not evidence that its
// base limit was selected. Unknown or partly staged scopes need clarification.
func stagedSharedReadback(text string, config map[string]any, catalog map[string][]string) string {
	riders := []string{thirdPartyMedical}
	who := "三者"
	switch {
	case sharedMedicalRequest.MatchString(text):
		riders = append(riders, driverMedical, passengerMedical)
		who = "三者、司机和乘客"
	case !oneSharedRider.MatchString(text):
		return ""
	}
	for _, key := range riders {
		if config[key] != "共享保额" || !slices.Contains(catalog[key], "共享保额") {
			return ""
		}
	}
	prefix := ""
	switch len(config) - len(riders) {
	case 0:
	case 1:
		limit, _ := config["三者险"].(string)
		if limit == "" || !slices.Contains(catalog["三者险"], limit) {
			return ""
		}
		prefix = "三者险按" + limit + "，"
	default:
		return ""
	}
	if len(riders) > 1 {
		return prefix + who + "的医保外用药都按共享保额。"
	}
	return prefix + who + "的医保外用药按共享保额。"
}
