package duplex

import (
	"regexp"
	"strings"

	"github.com/chuanmingliu/golive/internal/live"
)

// A final recap can be cut on a conversational particle after the actual
// explanation finished. Do not promote any partial span to a playback receipt.
// Only suppress a redundant retry of the same short polar question.
var recapTail = regexp.MustCompile(`^[\p{Han}，]{6,28}[哈呀啊哦]。$`)
var recapQualification = regexp.MustCompile(`但|不过|却|除非|如果|只有|还要|也要|另外|还有|以及|而且|或者|否则`)
var recapQuestion = regexp.MustCompile(`^([\p{Han}]{2,16})吗[？?。.]?$`)

func (e *Engine) redundantExplanationTail(t *Turn, completed, cutting string) bool {
	if t.resumePoint != nil || t.Scripted || t.Readout != "" || t.QuoteResult || t.quoteDelivery != nil ||
		!strings.HasSuffix(completed, "。") || !recapTail.MatchString(cutting) ||
		strings.ContainsAny(cutting, "一二三四五六七八九十百千万亿零两") ||
		!t.answerPlayed(completed+cutting) {
		return false
	}
	q := recapQuestion.FindStringSubmatch(strings.TrimSpace(t.Transcript))
	if q == nil || compoundDefinition.MatchString(q[1]) || separateIntent.MatchString(q[1]) {
		return false
	}
	// Require the topic and the questioned predicate in the delivered
	// explanation and its recap. A second independent topic remains pending.
	question := []rune(q[1])
	topic, predicate := string(question[:2]), string(question[len(question)-1:])
	body := strings.TrimPrefix(completed, t.Opened)
	if !strings.Contains(body, topic) || !strings.Contains(cutting, topic) ||
		!strings.Contains(body, predicate) || !strings.Contains(cutting, predicate) || recapQualification.MatchString(cutting) {
		return false
	}

	// A changed polarity may be a correction, even with the same topic.
	const negative = "不没未无非否"
	if strings.ContainsAny(body, negative) != strings.ContainsAny(cutting, negative) {
		return false
	}

	// Recheck the owner under the player lock. Only a closed segment has a
	// known full duration. Limit this exception to the last 120 ms and 5%
	// of that segment, not an estimated character count or the entire turn.
	p := e.player
	p.mu.Lock()
	defer p.mu.Unlock()
	n := len(p.spoken)
	if p.owner != t || p.pendingText != "" || n < 2 {
		return false
	}
	last, start := p.spoken[n-1], p.spoken[n-2].endMS
	left := last.endMS - p.heardMSLocked()
	return last.text == cutting && last.voiceEndMS > start && left <= 120 && left*20 <= last.endMS-start
}

// Compare only the named term and an entire closed definition. Copulas
// can vary, but the predicate, including negation, amounts and units, must
// be identical. A second pending clause or an unfinished qualifier is
// never discharged by a single matching sentence.
var namedDefinition = regexp.MustCompile(`^([\p{Han}]{1,12}?)(?:就是|指的是|是指|是)([\p{Han}]{4,48})。$`)

func definitionRestated(cp live.InterruptionContext, spoken string) bool {
	if cp.Completed != "" || !simpleDefinition.MatchString(cp.Request) || compoundDefinition.MatchString(cp.Request) {
		return false
	}
	match := namedDefinition.FindStringSubmatch(strings.TrimSpace(cp.Segment + cp.Draft))
	if match == nil {
		return false
	}
	topic, body := match[1], match[2]
	switch NormalizePhrase(cp.Request) {
	case "什么是" + topic, "啥是" + topic, topic + "是什么", topic + "什么意思", topic + "是什么意思", topic + "是啥意思", topic + "是啥":
	default:
		return false
	}
	for {
		sentence, rest, closed := strings.Cut(spoken, "。")
		if !closed {
			return false
		}
		m := namedDefinition.FindStringSubmatch(strings.TrimSpace(sentence) + "。")
		if m != nil && m[1] == topic && m[2] == body {
			return true
		}
		spoken = rest
	}
}
