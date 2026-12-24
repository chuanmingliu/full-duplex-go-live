package duplex

import (
	"regexp"
	"strings"
)

// Use only whole definition questions. An amount, a rate, or a change to the
// caller's own plan still needs the usual coverage and confirmation flow.
var deductibleDefinition = regexp.MustCompile(
	`^[哎诶欸嗯哦啊那]*(?:请问(?:一下)?|我(?:想)?问(?:你|您)?(?:一下子?|下))?` +
		`(?:(?:你|您)?(?:说的)?(?:这个|那个)|(?:保单|保险|车险|合同)(?:里|中)?的?)?` +
		`(?:免[赔费]额(?:是(?:什么|啥)(?:意思|含义)?|(?:什么|啥)意思)|(?:什么|啥)(?:是|叫)免[赔费]额)[啊呢呀]?$`)

func (e *Engine) deductibleReply(turn *Turn) string {
	if !strings.Contains(turn.Transcript, "免") {
		return ""
	}
	text := NormalizePhrase(turn.questionPrefix + turn.Transcript)
	if !deductibleDefinition.MatchString(text) {
		return ""
	}
	d := e.tools.quoteDelivery
	// A speculative question can arrive before the callback's cut receipt.
	active := d.automaticContinuation() || (d != nil && d.status == "pending" && d.total.owner != "")
	// A short direct answer must not displace a continuation the model
	// still owns. The player resumes interrupted single-plan callbacks.
	if cp := turn.interruption; cp != nil && !turn.separateRecovery && (!active || cp.ItemID != d.total.owner) {
		return ""
	}
	// Tencent can hear 免赔额 as 免费额. Interpret that spelling only in
	// an active quote, without rewriting the ASR transcript or history.
	if strings.Contains(text, "免费额") && e.pendingQuoteID() == "" && !active {
		return ""
	}
	// vehicle_insurance_concepts defines a contractual amount. Do not
	// infer a percentage or whether this customer's plan has a deductible.
	return "免赔额就是理赔时，按合同约定由您自己承担的损失金额。"
}
