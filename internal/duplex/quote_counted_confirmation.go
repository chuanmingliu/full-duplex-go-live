package duplex

import (
	"regexp"
	"strconv"
	"strings"
)

// A count alone is not consent. The caller must close edits explicitly
// and ask to compare the entire set on this final turn.
var noFurtherEdits = regexp.MustCompile(`^(?:没有(?:其他|别的)(?:要)?(?:调整|改动)了?|其他都?不变)`)
var pricePairQuestion = regexp.MustCompile(`^(?:(?:那|请问|请|帮我|给我)[，, ]*)*(?:三者险?[，, ]*)?(` + unambiguousLimit + `)[，, ]*(?:和|跟|与)[，, ]*(` + unambiguousLimit + `)[，, ]*(?:分别|各)(?:是多少钱|多少钱|多少保费)[？?。 ]*$`)
var baseLimitEcho = regexp.MustCompile(`^(?:嗯[，, ]*)?三者险(?:的)?(?:保额)?(?:是|保|为)?(` + unambiguousLimit + `)[，,。 ]`)

// Accept only a statement of the two tiers with the ordinary adjustment
// question. A promise, extra condition or additional tier needs interpretation.
var tierPairEcho = regexp.MustCompile(`^(?:(?:好[的嘞]?|嗯|那|行)[，, ]*)*(?:我按)?三者险(?:保额|对比)?[，, ]*(` + unambiguousLimit + `)(?:和|跟|、|与)(` + unambiguousLimit +
	`)(?:这)?(?:两个|两档)?(?:档位|方案)?(?:已经登记好了|分别给您算)?[，,。 ]*(?:其他保障(?:都)?(?:跟现在一样|保持不动|按刚才的默认方案不变|不变|保持不变)[，,。 ]*)?(?:您看|请问|您)?(?:还有(?:其他|别的)(?:保障)?(?:要|需要)调整吗|其他保障还需要改吗)[？?]$`)

var currentLiabilityQuestion = regexp.MustCompile(`^(?:那|请问)?(?:这个价里|这份方案里|这里面|默认方案的?)?(?:第三者责任险|三者险?)(?:的)?(?:保额(?:是|有)?多少(?:万)?|是?多少(?:万)?保额的?)(?:呢|啊)?$`)

// Bind the immediately preceding answer before commit replaces lastCommitted.
// A generated answer or an offer from the assistant cannot set the topic.
func (e *Engine) previousLiabilityLimit(t *Turn) string {
	prev := e.lastCommitted
	if prev == nil || t.interruption != nil || !e.confirmsQuoteRevisions() || !pricePairQuestion.MatchString(strings.TrimSpace(t.Transcript)) ||
		!currentLiabilityQuestion.MatchString(NormalizePhrase(prev.Transcript)) || prev.questionPrefix != "" {
		return ""
	}
	prev.mu.Lock()
	spoken, complete := prev.Spoken, prev.completedNaturally
	prev.mu.Unlock()
	if !complete || len(spokenLimits(spoken)) != 1 {
		return ""
	}
	return echoedBaseLimit(spoken)
}

func echoedBaseLimit(text string) string {
	if b := baseLimitEcho.FindStringSubmatch(strings.TrimSpace(text)); b != nil {
		return canonicalLiabilityAmount(b[1])
	}
	return ""
}

// Only echo a staged comparison after matching the caller's exact options
// with the catalog, the last audible limit and the current priced plan.
func (e *Engine) pricePairReadback(t *Turn, rev *pendingQuoteRevision) string {
	if len(rev.Configs) != 2 || len(rev.Config) != 0 || len(rev.Selection) != 0 || e.tools.quoteBaseDefault {
		return ""
	}
	limit := t.priorLiabilityLimit
	if cp := t.interruption; cp != nil && currentLiabilityQuestion.MatchString(NormalizePhrase(cp.Request)) {
		limit = echoedBaseLimit(cp.Completed)
	}
	m := pricePairQuestion.FindStringSubmatch(strings.TrimSpace(t.Transcript))
	if limit == "" || m == nil {
		return ""
	}
	a, b := canonicalLiabilityAmount(m[1]), canonicalLiabilityAmount(m[2])
	if rev.Configs[0]["三者险"] != a || rev.Configs[1]["三者险"] != b {
		return ""
	}
	base := comparedLiabilityBase(rev.Configs, rev.Memory, e.liabilityOptions())
	ts := e.tools
	task := ts.lastResult
	if base == nil || base["三者险"] != limit || task == nil || task.ID == "" || task.ID != ts.quoteTaskID ||
		ts.quoteTaskRevision+1 != ts.quoteRevisionSerial || task.Request.QuotePlanVersion != rev.PlanVersion ||
		ts.lastResultCut || !ts.lastResultComplete || !quoteResultMatchesMemory(task, rev.Memory) ||
		speechFacts(task, false).limits["三者险"] != limit {
		return ""
	}
	return "原方案三者险" + limit + "，再对比" + a + "和" + b + "，" + e.adjustmentQuestion()
}

// A split question can omit the coverage name. Require the completed base
// clause and a fully played comparison readback.
// The later confirmation may interrupt a different explanation, which keeps
// its own recovery entry. No amount comes from the confirmation itself.
func (e *Engine) countedComparisonID(text string, rev *pendingQuoteRevision) string {
	normalized := NormalizePhrase(text)
	m := countedComparison.FindStringSubmatch(normalized)
	r := rev.readback
	cp := e.lastCommitted.interruption
	if m == nil || !noFurtherEdits.MatchString(normalized) || r.comparison == nil ||
		len(rev.Configs) != 2 || len(rev.Config) != 0 || len(rev.Selection) != 0 || e.tools.quoteBaseDefault ||
		r.receipt != revisionReply("awaiting_confirmation", quoteRevisionSaved, rev) {
		return ""
	}
	base := comparedLiabilityBase(rev.Configs, rev.Memory, e.liabilityOptions())
	count := len(rev.Configs) + 1
	if base == nil ||
		(m[1] != strconv.Itoa(count) && m[1] != string([]rune("零一二三四五六七八九")[count])) {
		return ""
	}
	t := r.comparison
	t.mu.Lock()
	spoken, complete := t.Spoken, t.completedNaturally
	t.mu.Unlock()
	if !complete || t.ID != r.turnID || t.Revision != r.revision || t.continuationOrigin.turnID != rev.TurnID {
		return ""
	}
	if r.prompt != "" && spoken == r.prompt && e.pricePairReadback(e.lastCommitted, rev) == r.prompt {
		return rev.ID
	}
	if cp == nil || base["三者险"] != echoedBaseLimit(cp.Completed) {
		return ""
	}
	for _, pair := range [][]string{pricePairQuestion.FindStringSubmatch(strings.TrimSpace(r.request)), tierPairEcho.FindStringSubmatch(strings.TrimSpace(spoken))} {
		if pair == nil || canonicalLiabilityAmount(pair[1]) != rev.Configs[0]["三者险"] || canonicalLiabilityAmount(pair[2]) != rev.Configs[1]["三者险"] {
			return ""
		}
	}
	return rev.ID
}
