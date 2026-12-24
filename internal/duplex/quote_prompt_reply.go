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

// A request to add all three shared riders can include a request to reprice.
// Neither clause authorizes bypassing the existing confirmation step.
var sharedMedicalRequest = regexp.MustCompile(`^(?:那|请|麻烦|帮我)*(?:这|那)?(?:三|3)[项类](?:医保外用药)?(?:都|全部)?(?:按|选|用)共享保额(?:加上|加进去)?(?:(?:然后|再)?(?:重新)?报(?:一下|个)?(?:总价|价|价格))?(?:吧)?$`)

// This is a readback of a successful stage, never a confirmation or a quote.
// Match the actual tool receipt against current state, including its note:
// some clarification results have the same status but a different instruction.
func (e *Engine) quotePromptReply(p *pendingResponse) string {
	if !e.confirmsQuoteRevisions() || p.turn == nil || len(p.calls) != 1 || p.calls[0].Name != "quote_total" ||
		p.generatedAck || p.scripted != "" || e.waitingAnswer != nil || e.obligations.pending() {
		return ""
	}
	t, rev := p.turn, e.tools.quoteRevision
	if rev == nil || rev.TurnID != t.ID || rev.NeedsMedical || rev.ResumeBreakdown || len(e.tools.unresolvedQuoteRequests) != 0 ||
		t.Transcript == "" || t.interruption != nil || t.resumePoint != nil || t.combined != nil || t.separateRecovery ||
		t.waitingAnswerFor != nil || t.waitingTask != "" || t.Dead() {
		return ""
	}
	t.mu.Lock()
	started := strings.TrimSpace(t.Response) != ""
	t.mu.Unlock()
	if started || p.outputs[p.calls[0].ID] != revisionReply("awaiting_confirmation", quoteRevisionSaved, rev) {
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
	if len(rev.Configs) == 0 && !strings.ContainsAny(t.Transcript, "?？") {
		if reply := stagedSharedReadback(NormalizePhrase(t.Transcript), rev.Config, catalog); reply != "" {
			return reply + question
		}
	}
	if len(rev.Config) == 1 && len(rev.Configs) == 0 {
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
	if len(rev.Config) == 0 && len(rev.Configs) == 2 {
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

// Bare amounts are meaningful only when they unambiguously refer to the
// preceding priced comparison and no new coverage topic displaced it.
func (e *Engine) quotedLiabilityChoice(limit string) bool {
	last := e.tools.lastResult
	if limit == "" || !slices.Contains(e.requestedLiability.tiers, limit) || last == nil || last.Tool.Name != "quote_total" || last.Cancelled() {
		return false
	}
	var quoted struct{ Configs []map[string]any }
	if json.Unmarshal(last.Request.Arguments, &quoted) != nil || len(quoted.Configs) < 2 {
		return false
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
