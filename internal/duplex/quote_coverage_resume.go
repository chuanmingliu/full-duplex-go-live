package duplex

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/chuanmingliu/golive/internal/segment"
)

// Each point is a complete, independently playable part of the actual
// interrupted callback. A price receipt alone cannot retire any of them.
type coveragePoint struct {
	text    string
	heardBy string
	// Keep the original until a follow-up has finished playing. A late cut
	// can replace its provisional receipt with a shorter completed prefix.
	partialBy string
	remainder string
}

var (
	nonCoverageText     = regexp.MustCompile(`保费|总价|合计|总共|一共|微信|报价|价格|元整`)
	coverageRequest     = regexp.MustCompile(`保障范围|保(?:什么|哪些)|(?:包含|包括|有|哪些).{0,6}(?:险种|保障|保险)|(?:讲|介绍|说).{0,6}(?:保障|险种)`)
	quotePriceOnly      = regexp.MustCompile(`(?:只|直接|就)(?:想|要|用)?(?:听|知道|说|报|讲|告诉我)?(?:总价|合计|总保费|价格|多少钱)|(?:不用|别|不要)(?:再)?(?:讲|介绍|说)(?:了|保障|险种|明细)`)
	coverageExplanation = regexp.MustCompile(`保障|保额|赔偿|赔付|保的|保您|保自|负责|承担|损失|包括|包含|保[了谁]|保对方|保别人|保第三方|管的`)
)

// A caller may add the request for details in a separate ASR final while
// the quotation runs. Only consider the current request and latest caller.
func (e *Engine) quoteCoverageScope(turn *Turn) (requested, priceOnly bool) {
	request := turn.originalRequest()
	for i := len(e.history) - 1; i >= 0; i-- {
		if e.history[i].Role != provider.RoleUser {
			continue
		}
		latest := e.history[i].Content
		if quotePriceOnly.MatchString(latest) || coverageRequest.MatchString(latest) {
			request = latest
		}
		break
	}
	priceOnly = quotePriceOnly.MatchString(request)
	return !priceOnly && coverageRequest.MatchString(request), priceOnly
}

func (d *quoteDelivery) coverageRemaining() int {
	count := 0
	for _, p := range d.coverage {
		if p.heardBy == "" {
			count++
		}
	}
	return count
}

func (d *quoteDelivery) unheardCoverage() []string {
	var parts []string
	for _, p := range d.coverage {
		if p.heardBy == "" {
			parts = append(parts, p.resumeText())
		}
	}
	return parts
}

func (p coveragePoint) resumeText() string {
	if p.remainder != "" {
		return p.remainder
	}
	return p.text
}

func (d *quoteDelivery) noteCoveragePlayed(id, text string, truncated bool) bool {
	if len(d.coverage) == 0 {
		return false
	}
	played := quotePlaybackText(text)
	changed := false
	for i := range d.coverage {
		point := &d.coverage[i]
		if point.heardBy != "" && point.heardBy != id {
			continue
		}
		if truncated && point.partialBy == id {
			point.remainder, point.partialBy = "", ""
			changed = true
		}
		if strings.Contains(played, quotePlaybackText(point.resumeText())) {
			point.heardBy = id
			changed = true
			continue
		}
		if truncated && point.heardBy == id {
			point.heardBy = ""
			changed = true
		}
		if d.coverageRequested && id != d.total.owner && d.total.amount != "" {
			if tail, ok := remainingList(point.resumeText(), text); ok {
				point.partialBy, point.remainder = id, tail
				if tail == "" {
					point.heardBy = id
				}
				changed = true
			}
		}
	}
	return changed
}

// Use the saved answer, including the span in flight, rather than the
// interruption checkpoint, which omits that span. Never put a draft price,
// an incomplete sentence or a sales prompt into the coverage continuation.
func interruptedCoverage(d *quoteDelivery, turn *Turn) []coveragePoint {
	if d.priceOnly {
		return nil
	}
	turn.mu.Lock()
	draft := turn.streamingDraft
	if draft == "" {
		draft = turn.Response
	}
	turn.mu.Unlock()
	draft = segment.Normalize(draft)
	lines := quotedLines(d)
	mentioned := make([]bool, len(lines))
	var points []coveragePoint
	for _, part := range quoteSections(draft) {
		if !strings.HasSuffix(part, "。") && !strings.HasSuffix(part, "；") && !strings.HasSuffix(part, ";") {
			continue
		}
		var keep []string
		for _, phrase := range strings.Split(strings.TrimRight(part, "。；;"), "，") {
			if nonCoverageText.MatchString(phrase) || containsQuoteTotal(phrase, d.total.amount) {
				break
			}
			keep = append(keep, phrase)
		}
		clause := strings.TrimSpace(strings.Join(keep, "，"))
		if !strings.Contains(clause, "险") || (!coverageExplanation.MatchString(clause) && !(d.coverageRequested && strings.Count(clause, "险") > 1)) {
			continue
		}
		// Ignore unrelated suggestions. Match aliases as well as the plan's
		// own labels since spoken names may differ from the quoted line.
		if len(lines) > 0 {
			names := interruptedCoverageNames(clause)
			matched := false
			for i, line := range lines {
				if strings.Contains(clause, line.Coverage) || slices.Contains(names, line.Coverage) {
					mentioned[i] = true
					matched = true
				}
			}
			if !matched {
				continue
			}
		}
		points = append(points, coveragePoint{text: clause + "。"})
	}
	// The stream can end in the middle of another point. Fill only the
	// missing selections, never a second copy of the whole plan.
	if d.coverageRequested && (len(points) == 0 || !containsQuoteTotal(draft, d.total.amount)) {
		points = append(points, coverageSummary(lines, mentioned)...)
	}
	return points
}

func quotedLines(d *quoteDelivery) []rememberedQuoteLine {
	var result rememberedQuoteOption
	if json.Unmarshal(d.task.Result.Output, &result) != nil {
		return nil
	}
	return slices.DeleteFunc(result.Lines, func(line rememberedQuoteLine) bool {
		return strings.TrimSpace(line.Coverage) == "" || line.Choice == "不投保" || line.Choice == "否"
	})
}

func coverageSummary(lines []rememberedQuoteLine, mentioned []bool) []coveragePoint {
	var items []string
	for i, line := range lines {
		if mentioned != nil && mentioned[i] {
			continue
		}
		name := strings.TrimSpace(line.Coverage)
		choice := strings.TrimSpace(line.Choice)
		if choice == "投保" || choice == "是" {
			choice = ""
		}
		items = append(items, name+choice)
	}
	if len(items) == 0 {
		return nil
	}
	return []coveragePoint{{text: "这份方案包括" + strings.Join(items, "、") + "。"}}
}
