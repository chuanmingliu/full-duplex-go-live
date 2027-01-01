package duplex

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// Stop on caller-directed questions. A speaker can still introduce a
// definition with a question or quote someone else's words. Only the
// playback receipt reserves the floor.
var addressedQuestion = regexp.MustCompile(
	`(?:您|你|请问|咱们|要不要|需不需要|能不能|方便|是否需要|需要我|想不想|选哪|改到多少|调到多少|怎么称呼)|` +
		`(?:吗|对不对|行不行|好不好|可以不可以|对吧|是吧|行吧|没错吧|是不是|怎么样|如何)[呢呀啊]?$|` +
		`(?i)\b(?:you|your|shall we|should i|may i|can i|is that|does that|which one|any questions|right|okay)\b`)
var illustrativeQuestion = regexp.MustCompile(`(?i)^(?:比如说?|例如|举个例子|您知道吗|你知道吗|你可能会问|您可能会问|did you know\b|for example\b)`)

// Indirect speech can contain a complete question without inviting a reply.
// Keep this exception to period-ended paraphrases, not confirmations.
var reportedQuestion = regexp.MustCompile(`(?:听到|听见|听清)(?:了)?(?:您|你)(?:说|问)|(?:您|你)(?:刚才)?问的是|(?:问题|提问)是`)

// Scan only newly arrived text. The existing draft supplies context across
// model deltas. No tokens are held while waiting for punctuation.
func replyThroughQuestion(prefix, delta string) (string, bool) {
	for i, r := range delta {
		if !strings.ContainsRune("？?。", r) {
			continue
		}
		end := i + utf8.RuneLen(r)
		body := prefix + delta[:i]
		if quotedQuestion(body) {
			continue
		}
		clause := body
		if pos := strings.LastIndexAny(body, "。！？?!；;\n"); pos >= 0 {
			_, size := utf8.DecodeRuneInString(body[pos:])
			clause = body[pos+size:]
		}
		clause = strings.TrimSpace(clause)
		if clause == "" || illustrativeQuestion.MatchString(clause) {
			continue
		}
		if r == '?' {
			token := clause[strings.LastIndexAny(clause, " \t\n")+1:]
			if strings.Contains(token, "://") || strings.HasPrefix(token, "www.") {
				continue
			}
		}
		if (r != '。' && addressedQuestion.MatchString(clause)) ||
			(r == '。' && asksForChoice.MatchString(clause) && !reportedQuestion.MatchString(clause)) {
			return delta[:end], true
		}
	}
	return delta, false
}

func quotedQuestion(s string) bool {
	return strings.LastIndex(s, "“") > strings.LastIndex(s, "”") ||
		strings.LastIndex(s, "「") > strings.LastIndex(s, "」") ||
		strings.LastIndex(s, "‘") > strings.LastIndex(s, "’") ||
		strings.Count(s, "\"")%2 != 0
}

// A bare connective starts a thought. It supplies no request to repeat the
// previous answer and no consent. Keep explicit questions and continuations.
func (e *Engine) danglingLead(text string) bool {
	if !e.opts.Cfg.Duplex.InterruptionRecovery || e.clientMode() || e.openingProtected() || e.openingInput != nil {
		return false
	}
	if !e.awaitingReply && (e.hold != nil || e.pendingInterruption != nil || e.obligations.pending()) {
		return false
	}
	switch strings.TrimRight(strings.TrimSpace(text), "。，,…") {
	case "那", "那么", "嗯那", "那我", "那我想", "不过":
		return true
	}
	return false
}
