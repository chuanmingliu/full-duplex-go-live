package duplex

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode"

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
		if (number != whole && number != spoken) || quoteLimitPrefix.MatchString(before) || quoteLimitSuffix.MatchString(after) {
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
