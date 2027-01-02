package duplex

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/chuanmingliu/golive/internal/provider"
)

var liabilityAmount = regexp.MustCompile(`(?:[0-9]+|[一二两三四五六七八九十百千]+)万`)

// A caller may repeat the premium after naming a tier. The 万 inside
// 一万零五百四十一 is part of the price, not another liability option.
var premiumPrefix = regexp.MustCompile(`(?:整单|保费|总价|合计|总共|一共)(?:保费)?(?:是|为|要|共|大概|差不多|就是)*$`)

// A currency amount may be repeated without a label ("按一万零五百元").
// Require digits below 万 so that a limit like 三百万元 still counts.
const yuanRemainder = `(?:[[:space:]]*[0-9零〇一二两三四五六七八九十百千])+[[:space:]]*(?:元|块钱?)`

var premiumRemainder = regexp.MustCompile(`^` + yuanRemainder)

func spokenLimits(text string) [][]int {
	matches := liabilityAmount.FindAllStringIndex(text, -1)
	limits := matches[:0]
	for _, pos := range matches {
		if premiumRemainder.MatchString(text[pos[1]:]) || premiumPrefix.MatchString(NormalizePhrase(text[:pos[0]])) {
			continue
		}
		limits = append(limits, pos)
	}
	return limits
}

func canonicalLiabilityAmount(amount string) string {
	n := strings.TrimSuffix(amount, "万")
	if i, err := strconv.Atoi(n); err == nil {
		return strconv.Itoa(i) + "万"
	}
	digits := map[rune]int{'一': 1, '二': 2, '两': 2, '三': 3, '四': 4, '五': 5, '六': 6, '七': 7, '八': 8, '九': 9}
	units := map[rune]int{'十': 10, '百': 100, '千': 1000}
	sum, digit := 0, 0
	for _, r := range n {
		if u := units[r]; u != 0 {
			if digit == 0 {
				digit = 1
			}
			sum += digit * u
			digit = 0
		} else {
			digit = digits[r]
		}
	}
	return strconv.Itoa(sum+digit) + "万"
}

const unambiguousLimit = `(?:[0-9]+|[一二两三四五六七八九](?:千|百(?:[一二三四五六七八九]十)?|十)?|十)万`

// A bare limit is only a unique identifier for a single-coverage comparison
// with distinct tiers from the active catalog.
func liabilityOnlyComparison(configs []map[string]any, options []string) bool {
	if len(configs) < 2 {
		return false
	}
	seen := make(map[string]bool, len(configs))
	for _, config := range configs {
		tier, _ := config["三者险"].(string)
		if len(config) != 1 || tier == "" || seen[tier] || !slices.Contains(options, tier) {
			return false
		}
		seen[tier] = true
	}
	return true
}

// A shorthand choice is only meaningful within a comparison. Keep the
// question punctuation: "选三百万的吧？" is not a decision.
var comparisonChoice = regexp.MustCompile(`^(?:(?:嗯|好|好的|那|我|就|请|给我)[，,、 ]*)*(?:选(?:择)?(?:的是)?|定)[，,、 ]*(` + unambiguousLimit + `)(?:的|这档|那档|这一档|那一档|那个|这个)?(?:吧|了)?[。！! ]*$`)

// A vocative may end in a question mark of its own. Only strip the
// greeting so that questions and negations in the choice remain intact.
var comparisonAddress = regexp.MustCompile(`^(?:(?:嗯|好|好的|那|你好|您好|喂)[，,、 ]*)?小翠儿?(?:你好|您好)?[，,、？?。！! ]*`)

// A caller can repeat the price alongside a choice. Only parse the choice;
// the spoken amount cannot set the price or confirm a pending revision.
var comparisonPriceEcho = regexp.MustCompile(`[，, ]+(?:就按|按|保费是|总价是)(?:[0-9一二两三四五六七八九十百千]+万)?` + yuanRemainder + `(?:吧|了)?[。！! ]*$`)

// Only a separate, complete question about the agent's name can follow a
// decision here. Never strip punctuation questioning the limit itself or
// ignore an extra condition, change, or alternative after the question.
var comparisonNameQuestion = regexp.MustCompile(`[，,。！!；; ]+(?:(?:对了|顺便问一下|顺便问下)[，, ]*)?(?:请问[，, ]*)?(?:[你您](?:叫什么(?:名字)?|的名字(?:是|叫)什么|怎么称呼)|怎么称呼[你您])(?:呢|啊|呀)?[？?。！! ]*$`)

func spokenComparisonChoice(text string) string {
	text = strings.TrimSpace(text)
	if question := comparisonNameQuestion.FindStringIndex(text); question != nil {
		text = text[:question[0]]
	}
	return standaloneComparisonChoice(text)
}

func standaloneComparisonChoice(text string) string {
	text = comparisonAddress.ReplaceAllString(strings.TrimSpace(text), "")
	if echo := comparisonPriceEcho.FindStringIndex(text); echo != nil {
		text = text[:echo[0]]
	}
	match := comparisonChoice.FindStringSubmatch(text)
	if match == nil {
		return ""
	}
	return canonicalLiabilityAmount(match[1])
}

// ASR can finalize the name of the coverage before the requested options.
// Carry only an explicit comparison into the immediately following list.
var liabilityComparisonLead = regexp.MustCompile(`^(?:我|那|想|要|请|麻烦|你|帮我|给我|先)*(?:(?:比较|对比)(?:一下)?(?:第三者责任险|三者险?)|(?:第三者责任险|三者险?)(?:我|想|要|先|再)*(?:比较|对比)(?:一下)?)$`)

// Keep the customer's explicit liability request across short follow-ups.
// Other products and riders have independent limits.
type liabilityRequest struct {
	awaitingTiers bool
	displaced     bool // a different coverage topic invalidated the previous comparison
	tiers         []string
	restricted    bool
}

func (r *liabilityRequest) hear(text string, options []string) {
	continuation := r.awaitingTiers
	r.awaitingTiers = false
	if len(options) == 0 {
		return
	}
	if strings.Contains(text, "医保") || strings.Contains(text, "乘客") || strings.Contains(text, "司机") || strings.Contains(text, "车损") || strings.Contains(text, "驾乘") || strings.Contains(text, "交强") || strings.Contains(text, "车价") {
		*r = liabilityRequest{displaced: true}
		return
	}
	if strings.Contains(text, "默认方案") && !strings.Contains(text, "按默认") {
		*r = liabilityRequest{displaced: true}
	}
	named := strings.Contains(text, "三者") || strings.Contains(text, "第三者")
	amounts := spokenLimits(text)
	if len(amounts) == 0 {
		r.awaitingTiers = named && liabilityComparisonLead.MatchString(NormalizePhrase(text))
		return
	}
	if !named && len(r.tiers) == 0 && !(continuation && len(amounts) >= 2) {
		return
	}
	// A question about an offered ceiling gives no permission to price it.
	if strings.Contains(text, "最高") || strings.Contains(text, "上限") || strings.Contains(text, "能赔") || strings.Contains(text, "能保") {
		return
	}
	if tier := spokenComparisonChoice(text); tier != "" {
		if len(r.tiers) >= 2 && slices.Contains(r.tiers, tier) && slices.Contains(options, tier) {
			*r = liabilityRequest{tiers: []string{tier}}
		}
		return
	}
	if !named && len(amounts) == 1 && !strings.Contains(text, "加") && !strings.Contains(text, "比") && !strings.Contains(text, "改") && !strings.Contains(text, "算") && !strings.Contains(text, "报") {
		return
	}
	appendTier := strings.Contains(text, "加上") || strings.Contains(text, "也加") || strings.Contains(text, "再和") || strings.Contains(text, "再跟")
	if !appendTier {
		r.tiers = nil
		r.restricted = false
	}
	start := 0
	for _, pos := range amounts {
		before := text[start:pos[0]]
		start = pos[1]
		if strings.Contains(before, "不要") || strings.Contains(before, "不用") || strings.Contains(before, "不选") {
			continue
		}
		amount := canonicalLiabilityAmount(text[pos[0]:pos[1]])
		if !slices.Contains(r.tiers, amount) {
			r.tiers = append(r.tiers, amount)
		}
		if !slices.Contains(options, amount) {
			r.restricted = true
		}
	}
}

func (r liabilityRequest) constrain(c provider.ToolCall, options []string) (provider.ToolCall, error) {
	if c.Name != "quote_total" || (!r.restricted && len(r.tiers) < 2) {
		return c, nil
	}
	var args map[string]json.RawMessage
	if err := json.Unmarshal([]byte(c.Arguments), &args); err != nil || args == nil {
		return c, fmt.Errorf("无法确认报价档位")
	}
	// Do not erase independent changes in a multi-coverage tool request.
	var config map[string]any
	var configs []map[string]any
	if raw := args["config"]; raw != nil {
		if err := json.Unmarshal(raw, &config); err != nil {
			return c, err
		}
	}
	if raw := args["configs"]; raw != nil {
		if err := json.Unmarshal(raw, &configs); err != nil {
			return c, err
		}
	}
	for _, v := range append(configs, config) {
		for k := range v {
			if k != "三者险" && k != "第三者责任险" {
				return c, fmt.Errorf("请分别核对其他险种的变更，三者险只比较客户明确要求的可选档位")
			}
		}
	}
	if action := args["revision_action"]; action != nil && len(config) == 0 && len(configs) == 0 {
		return c, nil // confirmation/cancellation refers to the validated staged selection
	}
	var variants []map[string]string
	for _, tier := range r.tiers {
		if slices.Contains(options, tier) {
			variants = append(variants, map[string]string{"三者险": tier})
		}
	}
	if len(variants) == 0 {
		return c, fmt.Errorf("客户要求的三者险档位不在本产品目录。可选档位为%s。请说明上限，等客户明确选档后再报价", strings.Join(options, "、"))
	}
	delete(args, "compare_coverage")
	delete(args, "config")
	delete(args, "configs")
	if len(variants) == 1 {
		args["config"], _ = json.Marshal(variants[0])
	} else {
		args["configs"], _ = json.Marshal(variants)
	}
	out, err := json.Marshal(args)
	c.Arguments = string(out)
	return c, err
}

func (e *Engine) liabilityOptions() []string {
	if e.tools == nil || e.tools.quoteBrief == nil {
		return nil
	}
	return e.quoteSchema().Options["三者险"]
}

// Explain unavailable limits before asking for confirmation or reading prices.
func (e *Engine) explainLiabilityLimit(text string) bool {
	r := e.requestedLiability
	if !r.restricted || e.tools == nil || e.hangingUp() {
		return false
	}
	t, ok := e.tools.byName["quote_total"]
	if !ok {
		return false
	}
	options := e.liabilityOptions()
	var available, missing []string
	for _, tier := range r.tiers {
		if slices.Contains(options, tier) {
			available = append(available, tier)
		} else {
			missing = append(missing, tier)
		}
	}
	mentioned := false
	for _, pos := range spokenLimits(text) {
		value := text[pos[0]:pos[1]]
		if slices.Contains(missing, canonicalLiabilityAmount(value)) {
			mentioned = true
		}
	}
	if !mentioned || strings.Contains(text, "最高") || strings.Contains(text, "上限") {
		return false
	}
	maxTier, maxValue := "", 0
	for _, tier := range options {
		value, err := strconv.Atoi(strings.TrimSuffix(tier, "万"))
		if err == nil && value > maxValue {
			maxTier, maxValue = tier, value
		}
	}
	if maxTier == "" {
		return false
	}
	e.abandonSpeculation("the requested liability tier is unavailable")
	turn := e.tracker.Begin(text, false)
	turn.MarkTranscriptFinal()
	e.commitTurn(turn)
	line := "这款三者险最高是" + maxTier + "，没有" + strings.Join(missing, "、") + "这一档。"
	if len(available) == 0 {
		line += "您想按哪一档算？"
	} else {
		response, _, _ := e.submitTask(backendJob{turn: turn}, provider.ToolCall{ID: "liability-" + turn.ID, Name: t.Name, Arguments: "{}"}, t)
		var reply struct{ Status string }
		_ = json.Unmarshal([]byte(response), &reply)
		switch reply.Status {
		case "running":
			line += "我给您查" + strings.Join(available, "和") + "的价格。"
		case "awaiting_confirmation":
			line += "按" + strings.Join(available, "和") + "给您算，可以吗？"
		default:
			line += "您要比较的是" + strings.Join(available, "和") + "，对吗？"
		}
	}
	pipe := e.newSpeechPipe(turn, false)
	pipe.Push(line)
	pipe.Close()
	turn.AppendResponse(line)
	return true
}
