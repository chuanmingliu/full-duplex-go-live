package duplex

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/chuanmingliu/golive/internal/tools"
)

// Keep the exact prepared total. Convert only the standard long, flat list
// into short utterances. Custom templates, comparisons and incomplete results
// must keep the text selected by the configured renderer.
func (t *Turn) setQuoteReadout(task *tools.Task, rendered string) {
	t.Readout = rendered
	if rendered == "" || task.Tool.Name != "quote_total" || !tools.ResultIsDefault(task.Result.Output) {
		return
	}
	if groups := defaultQuoteGroups(task.Result.Output, rendered); len(groups) != 0 {
		t.readoutGroups = groups
		t.Readout = strings.Join(groups, "")
	}
}

var spokenLimit = regexp.MustCompile(`^[0-9]+(?:[.][0-9]+)?(?:万|万元|元|亿|亿元)$`)

func defaultQuoteGroups(raw []byte, rendered string) []string {
	var q struct {
		rememberedQuoteOption
		Variants []json.RawMessage
	}
	if json.Unmarshal(raw, &q) != nil || q.Total == nil || len(q.Lines) < 3 || len(q.Skipped) != 0 || len(q.Variants) != 0 {
		return nil
	}
	total := "一共" + quoteAmount(*q.Total) + "元。"
	original := make([]string, len(q.Lines))
	premiums := make([]string, len(q.Lines))
	for i, l := range q.Lines {
		if l.Coverage == "" || l.Premium == nil || *l.Premium < 0 || (l.Choice != "" && !spokenLimit.MatchString(l.Choice)) {
			return nil
		}
		premiums[i] = quoteAmount(*l.Premium) + "元"
		original[i] = l.Coverage + l.Choice + "保费" + premiums[i]
	}
	if rendered != total+"其中"+strings.Join(original, "，")+"。" {
		return nil
	}

	// A shared limit only applies to adjacent items that really have the same
	// choice. Keep source order, even when the premiums differ.
	groups := []string{total}
	for i := 0; i < len(q.Lines); i++ {
		line := q.Lines[i]
		text := line.Coverage
		switch {
		case i+1 < len(q.Lines) && q.Lines[i+1].Choice == line.Choice:
			next := q.Lines[i+1]
			if line.Choice == "" {
				text += "是" + premiums[i] + "，" + next.Coverage + "是" + premiums[i+1]
			} else {
				text += "和" + next.Coverage + "各保" + line.Choice + "，保费分别是" + premiums[i] + "和" + premiums[i+1]
			}
			i++
		case line.Choice != "":
			text += "保" + line.Choice + "，保费是" + premiums[i]
		default:
			text += "是" + premiums[i]
		}
		groups = append(groups, text+"。")
	}
	return groups
}

// The standard grouped readout already answers a standalone request for the
// saved price. Finish on the final coverage line instead of asking the model
// for an unsolicited assessment. Custom wording and compound requests keep
// their normal continuation.
func (e *Engine) playDefaultPriceRequest(turn *Turn, task *tools.Task) bool {
	d := turn.quoteDelivery
	if d == nil || !d.groupedDefault || d.task != task || d.initialTurn != turn.ID ||
		d.status != "queued" || turn.Opening != "" || len(turn.readoutGroups) == 0 {
		return false
	}
	request := NormalizePhrase(turn.originalRequest())
	if !savedPriceAction.MatchString(request) && !initialPriceRequest.MatchString(request) && !defaultQuoteOnly.MatchString(request) {
		return false
	}
	e.playQuoteGroups(turn, turn.readoutGroups)
	return true
}
