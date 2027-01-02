package duplex

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/chuanmingliu/golive/internal/live"
)

// Some TTS segments end in a period even for spoken questions. Restrict
// these fallbacks to the final clause. An example or an answered question
// in the middle of an explanation does not hand the floor to the caller.
var asksForChoice = regexp.MustCompile(`(?:吗|对不对|好不好|行不行|可以不可以|是不是|怎么样|如何|(?:您|你)(?:说|看|觉得|选)呢|(?:您|你)[^。！？!?]{0,16}(?:哪[一几]?[个项种款档类家位天]|多少|怎么选|几点|什么时候)(?:[万块元钱人份个天]|合适|方便|比较好|呢|啊|呀){0,4})$`)

func (e *Engine) asksForReply(turn *Turn, spoken string) bool {
	if !e.opts.Cfg.Duplex.InterruptionRecovery || e.clientMode() || !turn.Committed() || IsBackchannel(turn.ID) {
		return false
	}
	s := strings.TrimSpace(spoken)
	if strings.HasSuffix(s, "?") || strings.HasSuffix(s, "？") {
		return true
	}
	s = strings.TrimRight(s, "。.!！ ")
	if i := strings.LastIndexAny(s, "。！？!?；;，,"); i >= 0 {
		_, n := utf8.DecodeRuneInString(s[i:])
		s = s[i+n:]
	}
	return asksForChoice.MatchString(strings.TrimSpace(s))
}

func singleProposalQuestion(text string) bool {
	body := strings.TrimRight(text, "?？")
	return len(body) < len(text) && !strings.ContainsAny(body, "。！？!?；;")
}

// A question offered by the assistant after a complete answer is not a
// second unanswered caller request. Discard only optional invitations,
// never an open fact, choice of coverage, or request for confirmation.
var optionalInvitation = regexp.MustCompile(`(?i)^(?:(?:那|请问|您|你)*(?:还有(?:什么|其他|别的)(?:问题|想问的|想了解的)|要不要我(?:再)?举个例子|需要我(?:再)?举个例子|听明白了|听清楚了)(?:吗|呢|么)?|(?:would you like (?:an|another) example|any (?:other |more )?questions|does that make sense))\s*[?？]$`)

func onlyInvitationRemains(cp *live.InterruptionContext) bool {
	heard := strings.TrimSpace(cp.Completed)
	if !strings.HasSuffix(heard, "。") && !strings.HasSuffix(heard, ".") {
		return false
	}
	if len([]rune(heard)) < 7 || progressClause.MatchString(heard) || holdingReply.MatchString(NormalizePhrase(heard)) {
		return false
	}
	return optionalInvitation.MatchString(strings.TrimSpace(cp.Segment + cp.Draft))
}
