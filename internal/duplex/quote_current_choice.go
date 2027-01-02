package duplex

import (
	"encoding/json"
	"reflect"
	"strings"
)

// A standalone choice of the active comparison base changes nothing. Keep
// the punctuation inside the amount and the caller's question marks. Accept
// the ASR spelling of the agent's name only in the leading address.
func (e *Engine) currentChoiceReply(turn *Turn) string {
	if turn.Scripted || turn.separateRecovery || e.waitingAnswer != nil || !strings.Contains(turn.Transcript, "选") {
		return ""
	}
	text := strings.TrimSpace(turn.Transcript)
	text = comparisonAddress.ReplaceAllString(strings.Replace(text, "小崔", "小翠", 1), "")
	text = strings.TrimSuffix(strings.TrimRight(text, "。！! "), "方案")
	m := comparisonChoice.FindStringSubmatch(text)
	if m == nil {
		return ""
	}
	tier := canonicalLiabilityAmount(m[1])
	if e.verifiedComparedTier(tier) == nil {
		return ""
	}
	// Verification also accepts genuine alternatives. Require the complete
	// base to equal the active selection before skipping the model.
	var base struct{ Selection map[string]any }
	var current struct{ Quote map[string]any }
	snap, _ := e.memorySnapshot()
	if json.Unmarshal(e.tools.lastResult.Result.Output, &base) != nil || base.Selection["三者险"] != tier ||
		json.Unmarshal(snap, &current) != nil || !reflect.DeepEqual(current.Quote, base.Selection) {
		return ""
	}
	return "好，三者险就按" + tier + "。"
}
