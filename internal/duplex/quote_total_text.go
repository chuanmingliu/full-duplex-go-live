package duplex

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/chuanmingliu/golive/internal/tools"
)

// A fixed continuation is safe only for a single, complete CNY quote.
// Never infer a total from the user's request or the individual premiums.
func recoverableQuoteTotal(task *tools.Task) string {
	if task == nil || task.Tool.Name != "quote_total" || task.Cancelled() || task.Result.Err != nil {
		return ""
	}
	// Some services return only the base plan if comparison pricing failed.
	var request struct {
		Configs         []json.RawMessage
		CompareCoverage string `json:"compare_coverage"`
	}
	if args := task.Request.Arguments; len(args) != 0 && (json.Unmarshal(args, &request) != nil ||
		len(request.Configs) > 0 || request.CompareCoverage != "") {
		return ""
	}
	var result struct {
		rememberedQuoteOption
		Status, Currency string
		Variants         []json.RawMessage
	}
	if json.Unmarshal(task.Result.Output, &result) != nil || result.Status != "quote" ||
		(result.Currency != "" && result.Currency != "CNY") || result.Error != "" ||
		len(result.Skipped) != 0 || len(result.Variants) != 0 || result.Total == nil || *result.Total < 0 {
		return ""
	}
	return quoteAmount(*result.Total)
}

var (
	quoteNumberToken = regexp.MustCompile(`[0-9十百千万亿]+(?:,[0-9]{3})*(?:[.][0-9]+)?`)
	quoteLimitPrefix = regexp.MustCompile(`(?:保额|额度|限额|赔偿上限|保障金额|最多赔|最高赔|保到)(?:是|为|有|到|可达)?[：:]?(?:人民币|￥|¥)?$`)
	quoteTotalPrefix = regexp.MustCompile(`(?:总价|总额|总保费|保费合计|合计|总计|共计|1共|总共|加起来|人民币|￥|¥)(?:是|为|要|算下来)?[：:]?$`)
	quoteAmountEnd   = regexp.MustCompile(`^(?:$|[。，！；！？,;!?]|左右|整|了)`)
	quoteLimitSuffix = regexp.MustCompile(`^(?:元|块)(?:的)?(?:保额|额度|限额|保障)`)
	// A single digit after 块 is tenths of a yuan only at a clause
	// boundary. Keep explicit 角/分, trailing digits and units separate.
	quoteSpokenJiao   = regexp.MustCompile(`^块([0-9])(?:$|[。，！；！？,;!?])`)
	quoteFractionTail = regexp.MustCompile(`^(?:元|块)(?:([0-9])角(?:([0-9])分)?|0?([0-9])分)`)
)

// Receipt matching is local to the amount's clause. The same number can
// occur in last year's price, a repair example, a deductible or a line item.
var otherMoneyRole = regexp.MustCompile(`(?:上次|上回|上年|上1(?:次|回|份|个)|去年|原来|原先|原方案|先前|之前|旧方案|旧保费|旧价格|调整前|不是|并非|并不|不等于|没有到|不能算作|举例|例子|例如|假设|比如|维修|修车|定损|赔款|赔付|免赔|自付|自费|单项|单独|分项|差价|贵了|便宜了|优惠了)`)

// A quoted limit may sit between the product and its line premium,
// even if that is the only paid item and equals the overall amount.
var linePremiumRole = regexp.MustCompile(`险(?:种)?(?:的)?(?:这项)?(?:(?:保额|保)?[0-9十百千.]+万)?(?:保费|价格|费用)?(?:是|为|要|共)?[：:]?$`)

func otherQuoteAmount(before string) bool {
	if i := strings.LastIndexAny(before, "。，,！？!?；;"); i >= 0 {
		_, n := utf8.DecodeRuneInString(before[i:])
		before = before[i+n:]
	}
	return otherMoneyRole.MatchString(before) || linePremiumRole.MatchString(before)
}

// Compare entire numeric tokens. A truncated decimal, a coverage limit, or
// digits inside a longer number are not evidence of price delivery.
func containsQuoteTotal(played, amount string) bool {
	if played == "" || amount == "" {
		return false
	}
	text := strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return -1
		case r >= '０' && r <= '９':
			return '0' + r - '０'
		case r == '〇':
			return '0'
		case r == '两':
			return '2'
		case r == '点' || r == '．':
			return '.'
		}
		for i, digit := range []rune("零一二三四五六七八九") {
			if digit == r {
				return '0' + rune(i)
			}
		}
		return r
	}, played)
	whole, fraction, _ := strings.Cut(amount, ".")
	spoken := quoteCardinal(whole)
	for _, m := range quoteNumberToken.FindAllStringIndex(text, -1) {
		before, after := text[:m[0]], text[m[1]:]
		number, cents, _ := strings.Cut(strings.ReplaceAll(text[m[0]:m[1]], ",", ""), ".")
		if (number != whole && number != spoken) || quoteLimitPrefix.MatchString(before) || quoteLimitSuffix.MatchString(after) || otherQuoteAmount(before) {
			continue
		}
		if tail := quoteFractionTail.FindStringSubmatch(after); tail != nil {
			if cents != "" {
				continue
			}
			cents = tail[1] + tail[2]
			if tail[3] != "" {
				cents = "0" + tail[3]
			}
		}
		if tail := quoteSpokenJiao.FindStringSubmatch(after); tail != nil {
			if cents != "" {
				continue
			}
			cents = tail[1]
		}
		if strings.TrimRight(cents, "0") != strings.TrimRight(fraction, "0") {
			continue
		}
		if strings.HasPrefix(after, "元") || strings.HasPrefix(after, "块") ||
			(quoteTotalPrefix.MatchString(before) && quoteAmountEnd.MatchString(after)) {
			return true
		}
	}
	return false
}

// Render the exact integer rather than interpreting ambiguous, cut-off
// utterances such as 一万零五百四. Digits are already normalized to ASCII.
func quoteCardinal(digits string) string {
	if len(digits) <= 1 || len(digits) > 8 {
		return digits
	}
	if len(digits) > 4 {
		high, low := digits[:len(digits)-4], digits[len(digits)-4:]
		prefix := quoteCardinal(high) + "万"
		if low == "0000" {
			return prefix
		}
		if low[0] == '0' {
			prefix += "0"
		}
		low = strings.TrimLeft(low, "0")
		if len(low) == 2 && low[0] == '1' {
			prefix += "1"
		} // 一万零一十
		return prefix + quoteCardinal(low)
	}
	var b strings.Builder
	gap := false
	for i, d := range digits {
		if d == '0' {
			gap = true
			continue
		}
		if gap {
			b.WriteByte('0')
			gap = false
		}
		place := len(digits) - 1 - i
		if !(i == 0 && d == '1' && place == 1) {
			b.WriteRune(d)
		}
		b.WriteString([...]string{"", "十", "百", "千"}[place])
	}
	return b.String()
}

// A free-form quote can put its total and a long explanation in a single
// synthesis segment. Isolate a leading price sentence so the player can
// acknowledge it independently. Do not infer playback from the text itself.
func (p *speechPipe) priceBoundary(text string) int {
	amount := p.turn.quoteReceiptAmount
	if amount == "" || p.readout || p.turn.Scripted {
		return 0
	}
	first, rest, ok := strings.Cut(text, "。")
	if !ok || strings.TrimSpace(rest) == "" || !containsQuoteTotal(first, amount) {
		return 0
	}
	return len(first) + len("。")
}
