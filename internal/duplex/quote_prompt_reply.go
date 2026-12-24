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
	options := e.quoteSchema().Options["三者险"]
	question := "还有其他保障要调整吗？"
	if e.tools.quoteRevisionSerial%2 == 0 {
		question = "其他保障还需要改吗？"
	}
	if len(rev.Config) == 1 && len(rev.Configs) == 0 {
		limit := liabilityLimit(strings.Replace(t.Transcript, "换成", "改成", 1))
		if limit == "" {
			limit = spokenComparisonChoice(t.Transcript)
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
