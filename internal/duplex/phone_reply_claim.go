package duplex

import (
	"regexp"
	"strings"
)

// A request for reporting instructions is narrower than a mention of a claim.
// Keep contact invitations and sales navigation blocked even in the first step.
var claimHow = regexp.MustCompile(`(?:(?:怎么(?:样)?|咋|如何|怎样|在哪[里儿]?)(?:能|可以|才能|去|来|在线|向保险公司|在(?:app|小程序|微信)[里上]?){0,3}报案|报案(?:的)?(?:流程|步骤|入口|怎么操作|该怎么报|怎么报))(?:是(?:什么|怎样的))?[啊呢呀嘛吗的哈]*$`)
var claimDecline = regexp.MustCompile(`不是(?:问|说|想问)(?:怎么|如何)报案|(?:不想|不用|不要|先不|暂时不|不|别|取消)报案`)
var claimPromotion = regexp.MustCompile(`报价|购买|下单|投保入口|投保页面|加个?好友|代您报案|帮您报案`)

const claimContact = "可以联系承保公司的客服报案，说明事故时间、地点和车辆受损情况。"

func claimQuestion(text string) bool {
	return claimHow.MatchString(text) && !claimDecline.MatchString(text)
}

// A restatement of the accident isn't an answer. Drop it before speech so
// that filtering the next clause can still provide a useful first step.
var claimLead = regexp.MustCompile(`^(?:嗯|哦|那|您|你|我|的|这个|这边|如果|要是|假如)+`)

func (f *phoneReply) claimEcho(clause string) bool {
	if f.claimRequest == "" || f.sent {
		return false
	}
	text := claimLead.ReplaceAllString(NormalizePhrase(clause), "")
	text = strings.TrimSuffix(strings.TrimRight(text, "啊呀呢"), "的话")
	return text == "" || text == "这种情况" || text == "情况" || strings.Contains(f.claimRequest, text)
}

func (f *phoneReply) claimFallback() string {
	if strings.HasSuffix(f.previous, NormalizePhrase(claimContact)) {
		f.clarified = true
		return "您是想找报案入口，还是想问报案时要准备哪些信息？"
	}
	return claimContact
}

// A bare process question can use the existing reporting instructions.
// Require the whole request to match. A real incident, a channel preference,
// an exception or a second question still needs the ordinary answer path.
var plainClaimProcess = regexp.MustCompile(`^(?:那|请问|我想问一下|请教一下|一般|如果|要是)*(?:异地|在外地|外地|本地)?(?:出险|发生事故|出了事故)?(?:了|后|的话)?(?:(?:怎么|如何|怎样|咋)(?:办理|进行)?报案|报案(?:流程是什么|怎么操作|怎么弄|怎么报|怎么办|如何办理|咋弄))(?:呢|啊|呀)?$`)

func (f *phoneReply) reportingSteps(input string) string {
	if !f.enabled || !plainClaimProcess.MatchString(NormalizePhrase(input)) || strings.HasSuffix(f.previous, NormalizePhrase(claimContact)) {
		return ""
	}
	return claimContact
}
