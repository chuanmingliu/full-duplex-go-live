package duplex

import (
	"encoding/json"
	"reflect"
	"regexp"
	"strings"
)

// Preserve punctuation inside the amount. Stripping punctuation first could
// turn a decimal or two alternatives into a different, valid tier.
var comparedTierQuestion = regexp.MustCompile(`^(?:那|请问|我问一下)?[，, ]*(?:三者险?|第三者责任险)?(` + unambiguousLimit + `)(?:的)?(?:那个|这个|那档|这档|那一档|这一档)?(?:方案)?(?:的)?[，, ]*(?:总价|总保费|保费合计)(?:是)?多少(?:钱|元)?(?:来着|呢|啊|呀)?[？?。.]?$`)

// A single alternative still forms a comparison with an explicitly known
// base tier. Neither an unpriced default nor the same tier twice qualifies.
func comparedLiabilityBase(configs []map[string]any, memory json.RawMessage, options []string) map[string]any {
	var m struct{ Quote map[string]any }
	if len(configs) == 0 || json.Unmarshal(memory, &m) != nil {
		return nil
	}
	base := map[string]any{"三者险": m.Quote["三者险"]}
	if !liabilityOnlyComparison(append([]map[string]any{base}, configs...), options) {
		return nil
	}
	return m.Quote
}

type tierPriceOption struct {
	rememberedQuoteOption
	Selection map[string]any
	Change    map[string]any
	Same      bool
}

// Validate each tier against the price service, rather than deriving prices
// from variant labels, a previously spoken amount or the difference.
func (o tierPriceOption) validFor(selection map[string]any) bool {
	if o.Same || o.Total == nil || *o.Total < 0 || o.Error != "" || len(o.Skipped) != 0 ||
		!reflect.DeepEqual(o.Selection, selection) {
		return false
	}
	seen := make(map[string]bool, len(o.Lines))
	for _, line := range o.Lines {
		if line.Coverage == "" || seen[line.Coverage] || line.Premium == nil || *line.Premium < 0 {
			return false
		}
		if _, ok := selection[line.Coverage]; !ok {
			return false
		}
		if line.Coverage == "三者险" && line.Choice != selection["三者险"] {
			return false
		}
		seen[line.Coverage] = true
	}
	return seen["三者险"] && len(seen) == len(selection)
}

// Called only after directQuoteReply's completed, uninterrupted result checks.
// Never select a plan or ask the tool to repeat a completed calculation.
func (e *Engine) comparedTierTotalReply(turn *Turn) string {
	m := comparedTierQuestion.FindStringSubmatch(strings.TrimSpace(turn.Transcript))
	if m == nil || turn.questionPrefix != "" || turn.waitingTask != "" || turn.QuoteResult || turn.Scripted ||
		turn.separateRecovery || turn.waitingAnswerFor != nil || turn.resumePoint != nil || turn.combined != nil {
		return ""
	}
	tier := canonicalLiabilityAmount(m[1])
	total := e.verifiedComparedTier(tier)
	if total == nil {
		return ""
	}
	return "三者险" + tier + "这档，总保费是" + quoteAmount(*total) + "元。"
}

// A single variant and a known base are two priced choices only if the
// complete, confirmed comparison is still current and was fully delivered.
func (e *Engine) verifiedComparedTier(tier string) *float64 {
	if !e.confirmsQuoteRevisions() || e.requestedLiability.displaced || e.requestedLiability.restricted || e.obligations.pending() {
		return nil
	}
	ts := e.tools
	if !ts.lastResultComplete || ts.lastResultCut || len(ts.tasks) != 0 || len(ts.deliveries) != 0 {
		return nil
	}
	// onTaskDone clears latest before delivery. quoteTaskID still binds the completed receipt.
	task, queued := e.speechQuote()
	if queued || task == nil || task != ts.lastResult || task.ID == "" || task.ID != ts.quoteTaskID || ts.latest["quote_total"] != "" ||
		ts.confirmedRevision == "" || ts.quoteTaskSingleRevision || ts.quoteBaseDefault || task.Request.QuoteBaseDefault {
		return nil
	}
	d := ts.quoteDelivery
	if d == nil || d.task != task || d.status != "complete" {
		return nil
	}
	for _, section := range d.sections {
		if !section.Selected || !section.Complete {
			return nil
		}
	}

	var request map[string][]map[string]any
	if json.Unmarshal(task.Request.Arguments, &request) != nil || len(request) != 1 {
		return nil
	}
	configs := request["configs"]
	selection := comparedLiabilityBase(configs, task.Request.Memory, e.liabilityOptions())
	if selection == nil {
		return nil
	}
	var q struct {
		tierPriceOption
		Status, Currency string
		Compare          bool
		Variants         []tierPriceOption
	}

	if json.Unmarshal(task.Result.Output, &q) != nil || !q.Compare || q.Status != "quote" || q.Currency != "CNY" ||
		len(q.Variants) != len(configs) ||
		!q.validFor(selection) {
		return nil
	}
	var total *float64
	if q.Selection["三者险"] == tier {
		total = q.Total
	}
	for i, variant := range q.Variants {
		selection["三者险"] = configs[i]["三者险"]
		if !reflect.DeepEqual(variant.Change, configs[i]) || !variant.validFor(selection) {
			return nil
		}
		if variant.Selection["三者险"] == tier {
			total = variant.Total
		}
	}
	return total
}
