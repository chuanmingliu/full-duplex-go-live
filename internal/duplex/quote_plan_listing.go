package duplex

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/chuanmingliu/golive/internal/tools"
)

// Only a whole question about one named entry qualifies. Never answer
// whether damage is covered under some other policy or an exclusion.
var planListingQuestion = regexp.MustCompile(`^(?:那|请问)?(?:这份报价里?|这个方案里?)?(.+?)(?:呢)?(?:有吗|有没有|有么)$`)

func planListingName(s tools.QuoteSelectionSchema, subject string) string {
	var name string
	for _, key := range []string{subject, subject + "险"} {
		for _, candidate := range []string{key, s.Aliases[key]} {
			if candidate == "" || !strings.HasSuffix(candidate, "险") {
				continue
			}
			_, known := s.Details[candidate]
			if !known && len(s.Options[candidate]) == 0 {
				continue
			}
			if name != "" && name != candidate {
				return ""
			}
			name = candidate
		}
	}
	return name
}

func (e *Engine) planListingReply(text string) string {
	match := planListingQuestion.FindStringSubmatch(text)
	if match == nil {
		return ""
	}
	task, queued := e.speechQuote()
	if queued || task == nil || task.ID == "" || task.ID != e.tools.quoteTaskID ||
		(e.tools.quoteDelivery != nil && e.tools.quoteDelivery.task != task) {
		return ""
	}
	name := planListingName(e.quoteSchema(), match[1])
	if name == "" {
		return ""
	}
	if recoverableQuoteTotal(task) == "" {
		return ""
	}
	var quote struct {
		Currency  string
		Lines     []rememberedQuoteLine
		Selection map[string]any
	}
	if json.Unmarshal(task.Result.Output, &quote) != nil || quote.Currency != "CNY" ||
		len(quote.Selection) == 0 || len(quote.Lines) == 0 {
		return ""
	}
	// The service returns the entire selected plan and its priced lines.
	// Missing from these means only "not separately listed", never "not insured".
	listed := false
	for _, line := range quote.Lines {
		if line.Coverage == "" || line.Premium == nil || *line.Premium < 0 {
			return ""
		}
		if line.Coverage == name {
			if listed {
				return ""
			}
			listed = true
		}
	}
	if listed != tools.QuoteSelected(quote.Selection[name]) {
		return ""
	}
	if listed {
		return "有，这份报价里列了" + name + "。"
	}
	return "这份报价里没单独列出" + name + "。"
}
