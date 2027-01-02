package duplex

import (
	"encoding/json"
	"math"
	"reflect"
	"slices"
	"strconv"

	"github.com/chuanmingliu/golive/internal/tools"
)

// The caller checks task ownership and confirmation. Here we bind each
// spoken tier to its submitted change, complete selection and actual total.
// A comparison is a preview. Never change the working plan or read a
// variant's label, which is display text and may disagree with its contents.
func (e *Engine) confirmedComparisonReadout(task *tools.Task, request string) []string {
	if task == nil || task.Tool.Name != "quote_total" || task.Cancelled() || task.Result.Err != nil {
		return nil
	}
	var args map[string][]map[string]any
	var memory struct{ Quote map[string]any }
	var q struct {
		tierPriceOption
		Status, Currency string
		Compare, Default bool
		Variants         []tierPriceOption
	}
	if json.Unmarshal(task.Request.Arguments, &args) != nil || len(args) != 1 ||
		json.Unmarshal(task.Request.Memory, &memory) != nil ||
		json.Unmarshal(task.Result.Output, &q) != nil || !q.Compare || q.Default ||
		q.Status != "quote" || q.Currency != "CNY" || q.Same {
		return nil
	}
	configs := args["configs"]
	coverage := comparisonDimension(memory.Quote, configs)
	if coverage == "" || len(configs) > 16 {
		return nil
	}
	schema := e.quoteSchema()
	options := schema.Options[coverage]
	base, _ := memory.Quote[coverage].(string)
	if !slices.Contains(options, base) || !spokenLimit.MatchString(base) ||
		!validComparisonOption(q.tierPriceOption, memory.Quote, coverage, schema.Aliases) {
		return nil
	}

	var joinedBase bool
	q.Variants, joinedBase = requestedPriceVariants(configs, q.tierPriceOption, q.Variants)
	if len(q.Variants) != len(configs) {
		return nil
	}
	// The event bridge can return the previous price with the new
	// alternative when the user interrupted it or beat its callback.
	includeBase := joinedBase && !e.playedBaseTotal(q.tierPriceOption)
	seen := make(map[string]bool)
	parts := make([]string, 0, len(configs)+1)
	for i, config := range configs {
		tier, _ := config[coverage].(string)
		v := q.Variants[i]
		if !spokenLimit.MatchString(tier) || !slices.Contains(options, tier) ||
			seen[tier] || !reflect.DeepEqual(v.Change, config) || v.Same != (tier == base) {
			return nil
		}
		seen[tier] = true
		memory.Quote[coverage] = tier // local decoded snapshot only
		if !validComparisonOption(v, memory.Quote, coverage, schema.Aliases) ||
			(v.Same && (*v.Total != *q.Total || !reflect.DeepEqual(v.Lines, q.Lines))) {
			return nil
		}
		// Keep each tier independently understandable when resuming
		// a cut list. A single alternative also explains the difference.
		label := "总价"
		if len(configs) == 1 && !includeBase {
			label = "这档总保费是"
		}
		sentence := coverage + tier + label + quoteAmount(*v.Total) + "元"
		if len(configs) == 1 && !v.Same && !includeBase {
			// Compare the two quoted totals in fen, never infer a premium
			// or a missing total from a provider's difference.
			diff := math.Round(*v.Total*100) - math.Round(*q.Total*100)
			if diff != 0 {
				direction := "多"
				if diff < 0 {
					direction = "少"
				}
				sentence += "，比" + base + "那档" + direction + quoteAmount(math.Abs(diff)/100) + "元"
			}
		}
		parts = append(parts, sentence+"。")
	}
	// The caller may explicitly count the current tier alongside the
	// alternatives. Add it once only when it explains the extra count.
	if m := countedComparison.FindStringSubmatch(NormalizePhrase(request)); m != nil {
		matches := func(n int) bool {
			return n <= 9 && (m[1] == strconv.Itoa(n) || m[1] == string([]rune("零一二三四五六七八九")[n]) || (n == 2 && m[1] == "两"))
		}
		switch {
		case matches(len(parts)):
			includeBase = false
		case !seen[base] && matches(len(parts)+1):
			includeBase = true
		default:
			return nil
		}
	}
	if includeBase && !seen[base] {
		first := coverage + base + "总价" + quoteAmount(*q.Total) + "元。"
		parts = append([]string{first}, parts...)
	}
	return parts
}

func validComparisonOption(o tierPriceOption, selection map[string]any, coverage string, aliases map[string]string) bool {
	if o.Total == nil || *o.Total < 0 || math.Round(*o.Total*100)/100 != *o.Total ||
		o.Error != "" || len(o.Skipped) != 0 || !reflect.DeepEqual(o.Selection, selection) ||
		len(o.Lines) != len(selection) {
		return false
	}
	tier, ok := selection[coverage].(string)
	return ok && tier != "" && completePriceLines(o.Lines, selection, aliases)
}

// A provider may echo the unchanged inputs alongside the requested
// tier. They must all agree with this same quote's base. The underlying
// request and every returned Change are still compared in full.
func comparisonDimension(base map[string]any, configs []map[string]any) string {
	var dimension string
	for _, cfg := range configs {
		if !validRevisionConfig(cfg) {
			return ""
		}
		for name, value := range cfg {
			old, ok := base[name]
			if !ok {
				return ""
			}
			if len(cfg) == 1 || !reflect.DeepEqual(old, value) {
				if dimension != "" && dimension != name {
					return ""
				}
				dimension = name
			}
		}
	}
	return dimension
}

// cmd/quotation-events expands a single incremental comparison with
// the preceding config. Only unwrap its leading entry if it proves it is
// the unchanged base. No surplus or reordered alternative can be ignored.
func requestedPriceVariants(configs []map[string]any, base tierPriceOption, variants []tierPriceOption) ([]tierPriceOption, bool) {
	if len(configs) != 1 || len(variants) != 2 {
		return variants, false
	}
	prior := variants[0]
	if !prior.Same || prior.Total == nil || base.Total == nil || *prior.Total != *base.Total ||
		prior.Error != "" || len(prior.Skipped) > 0 || !validRevisionConfig(prior.Change) ||
		!reflect.DeepEqual(prior.Selection, base.Selection) || !reflect.DeepEqual(prior.Lines, base.Lines) {
		return nil, false
	}
	for key, val := range prior.Change {
		if !reflect.DeepEqual(base.Selection[key], val) {
			return nil, false
		}
	}
	return variants[1:], true
}

func (e *Engine) playedBaseTotal(base tierPriceOption) bool {
	prev := e.tools.quoteDelivery
	if prev == nil || prev.task == nil || prev.total.heardBy == "" || prev.total.pending ||
		prev.total.amount != quoteAmount(*base.Total) {
		return false
	}
	var q struct{ Selection map[string]any }
	return json.Unmarshal(prev.task.Result.Output, &q) == nil && reflect.DeepEqual(q.Selection, base.Selection)
}
