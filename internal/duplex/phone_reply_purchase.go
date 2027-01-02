package duplex

import (
	"regexp"
	"strings"

	"github.com/chuanmingliu/golive/internal/provider"
)

// Permission to explain an operation is local to the caller's question.
// A buying decision, pricing question or mention of an earlier order is
// not permission to promote a checkout channel.
const checkoutAction = "(?:购买|买|下单|投保|付款|支付|付钱|缴费|交费)"

var checkoutHow = regexp.MustCompile(
	"(?:怎么(?:样)?|咋|如何|怎样|[在从去到]?哪[儿里]?)(?:能|可以|才能|去|来|直接|在线|继续|办理|完成|进行|在(?:微信|小程序|app)[里上]?){0,3}" + checkoutAction +
		"(?:这(?:个|份|款|套)?)?(?:方案|车险|保险|保单)?[啊呢呀嘛吗的哈]*$|" +
		checkoutAction + "(?:的)?(?:流程|步骤|入口|方式|渠道|链接|怎么操作)")
var checkoutDecline = regexp.MustCompile("不是(?:问|说|想问)(?:怎么|如何)" + checkoutAction + "|(?:不想|不考虑|不要|不用|先不|暂时不|不|别|取消)(?:再|继续|马上|现在)?" + checkoutAction)
var declinedChannel = regexp.MustCompile("(?:不想|不要|不用|不看|别|先不|不加|不点|没空).{0,6}(?:微信|小程序|链接|页面|app)|(?:微信|小程序|链接|页面|app)(?:我)?(?:先|暂时)?不(?:看|用|加|点)|电话里(?:说|讲|聊|问)")

// Authorizing self-service instructions never authorizes sending, adding a
// contact or placing an order. These are checked even after a safe sentence.
var checkoutPitch = regexp.MustCompile(
	"服务通知|扫一扫|扫码|好友|加微|加(?:一下|上|下)?我|加.{0,6}(?:微信|企微)|关注|添加|发给|发送|发到|发过|发了|已发|发您|发你|发来的|发的.{0,6}(?:报价|投保|产品|链接|小程序)|已经?收到.{0,6}(?:报价|链接|小程序)|" +
		"(?:我|这边|稍后|马上|给您|给你).{0,12}(?:发|加[个一上下您你]|帮您(?:投保|下单|付款))")

// Opening a channel alone does not tell the caller how to purchase. Keep
// that introduction with its next step, even across streamed sentences.
var checkoutNavigation = regexp.MustCompile(`(?i)^(?:那|您|你|请|可以|需要|只要|先|直接|只需|再|然后|这边)*(?:进入|打开|点开|登录|去|点进|登上)(?:手机上?的?|这个|那个|咱们的|您的)?(?:微信|小程序|app|报价小程序|投保页面|报价链接|链接|页面|公众号)(?:里|上|就行|一下)?$`)

var emptyInvitation = regexp.MustCompile("^(?:您|你)?还(?:有|想)(?:哪儿|哪里|什么|其他|别的).{0,6}(?:了解|咨询|问)[的吗呢么]*$")

func checkoutQuestion(text string) bool {
	return checkoutHow.MatchString(text) && !checkoutDecline.MatchString(text)
}

// Read the unrendered user and assistant messages on the engine loop. Never infer
// consent from an assistant suggestion or from the selected skill.
func (f *phoneReply) readHistory(messages []provider.Message) {
	if !f.enabled {
		return
	}
	sameQuestion := f.purchase
	for i := len(messages) - 1; i >= 0; i-- {
		m := messages[i]
		if m.Role == provider.RoleAssistant && (sameQuestion || f.previous == "") {
			text := NormalizePhrase(m.Content)
			if f.previous == "" {
				f.previous = text
			}
			if sameQuestion {
				for j, reply := range checkoutHelp {
					if strings.HasSuffix(text, NormalizePhrase(reply)) {
						f.checkoutUsed[j] = true
					}
				}
			}
		}
		if m.Role == provider.RoleUser {
			text := NormalizePhrase(m.Content)
			if declinedChannel.MatchString(text) {
				f.checkout = false
				f.claimNavigation = false
			}
			if !checkoutQuestion(text) {
				sameQuestion = false
			}
		}
		if f.previous != "" && !f.checkout && !f.claimNavigation && !sameQuestion {
			return
		}
	}
}

const checkoutSteps = "先核对车辆信息、险种和保费，确认无误后提交投保，再按提示付款。"

// Exhaust each concrete step or diagnostic once in a checkout exchange.
// New subjects reset this short history, but do not erase a channel refusal.
var checkoutHelp = [...]string{
	checkoutSteps,
	"从您选好的报价方案进入投保，检查投保信息后再确认支付。",
	"您是还没找到投保入口，还是到了付款这一步？",
}

func (f *phoneReply) fallback(input string) string {
	text := NormalizePhrase(input)
	if checkoutDecline.MatchString(text) {
		return "好的。"
	}
	if f.purchase {
		for i, reply := range checkoutHelp {
			if !f.checkoutUsed[i] {
				f.clarified = strings.HasSuffix(reply, "？")
				return reply
			}
		}
		f.clarified = true
		const locate = "您现在看到哪一步了？"
		if strings.HasSuffix(f.previous, NormalizePhrase(locate)) {
			return "是找不到入口，还是提交不了？"
		}
		return locate
	}
	f.clarified = true
	reply := "您还有哪儿想了解的？"
	if rejoined.MatchString(text) {
		reply = "刚才哪一点需要我再说说？"
	}
	if strings.HasSuffix(f.previous, NormalizePhrase(reply)) {
		if documentNamePattern.MatchString(text) {
			return "您想确认能不能开具，还是想问办理步骤？"
		}
		return "刚才没答到您的问题，您想先确认哪一点？"
	}
	return reply
}

var documentNamePattern = regexp.MustCompile(documentName)

// A standalone procedure question needs no lookup or external action. Do
// not shortcut a quote, channel question, refusal or compound request.
var plainCheckout = regexp.MustCompile(`^(?:那|好|请问|我说|我问的是|我想问|然后|后面|接下来|这个|这份|方案|车险|我|要|应该)*(?:怎么(?:样)?|咋|如何|怎样)(?:能|可以|才能|去|来|直接|继续|办理|完成|进行)*(?:购买|买|投保|下单)(?:这(?:个|份|款|套)?)?(?:方案|车险|保险|保单)?[啊呢呀嘛吗的哈]*$`)

func (f *phoneReply) procedureReply(input string) string {
	if !f.purchase || !plainCheckout.MatchString(NormalizePhrase(input)) {
		return ""
	}
	// If the caller repeats their question after hearing the process,
	// focus on the entry point. Leave subsequent troubleshooting open.
	for i, reply := range checkoutHelp[:2] {
		if !f.checkoutUsed[i] {
			return reply
		}
	}
	return ""
}

// A complete “请问。” yields the floor back to the caller. Do not
// normalize trailing commas or other unfinished prefixes into this cue.
// As with other direct replies, a speculative draft still waits for the
// matching ASR final and is discarded if the full question follows.
func (e *Engine) questionLead(turn *Turn) bool {
	ts := e.tools
	return strings.TrimSpace(turn.Transcript) == "请问。" && !turn.typedInput && !turn.Scripted &&
		turn.Readout == "" && turn.Opening == "" && e.pendingInterruption == nil && e.waitingAnswer == nil &&
		ts != nil && ts.quoteRevision == nil && len(ts.unresolvedQuoteRequests) == 0 &&
		len(ts.tasks) == 0 && len(ts.deliveries) == 0 && !e.currentQuoteDelivery().automaticContinuation()
}

// A receipt for what was just heard can close an invitation. It cannot
// dismiss a substantive reply, and a request to repeat stays open.
var heardReceipt = regexp.MustCompile(`^(?:嗯|好|好的)?(?:两个|两种|两档|这两个|这两种|这两档)?都?听(?:到|清楚|清)了$`)

// Leave the floor open after a standalone receipt. The caller has not
// selected a plan or authorized a change. Pending edits and callbacks
// keep the ordinary turn handling.
func (e *Engine) heardQuoteReceipt(input string) bool {
	return !strings.ContainsAny(input, "？?") && heardReceipt.MatchString(NormalizePhrase(input)) &&
		e.tools != nil && e.tools.quoteRevision == nil && len(e.tools.unresolvedQuoteRequests) == 0 &&
		e.waitingAnswer == nil && e.pendingQuoteID() == "" && e.hasQuotedSelection()
}

// An echo of the caller's receipt is not an unanswered question. Only
// strip that prefix after a standalone receipt. Classify the remaining
// draft separately to keep any unfinished price, condition or explanation.
var receiptEcho = regexp.MustCompile(`^(?:嗯|好|好的|对|那)*(?:您|你)?(?:这?两(?:个|档|种)(?:方案|报价|保额|价格)?)?(?:您|你)?都?听(?:到|清楚|清)了`)
var receiptClose = regexp.MustCompile(`^就(?:行|好)了?(?:还有(?:哪儿|哪里|什么)不清楚的(?:跟我说|可以问我))?$`)
var choiceInvitation = regexp.MustCompile(`^那?(?:您|你)(?:更)?(?:倾向|想选|打算选|考虑)(?:于)?哪(?:一)?(?:个|种|档)(?:方案|保额)?(?:呢|吗)?$`)

// The speaker may put the plan before or after “您觉得”. Only a
// standalone request for feedback is disposable. Keep any confirmation,
// recommendation, price or condition attached to that same draft.
const feedbackSubject = `(?:这个|这份|这套|这两个|这两档)?(?:报价方案|报价|价格|方案)`

var quoteFeedback = regexp.MustCompile(`^(?:嗯|好|好的|那)*(?:[您你](?:觉得|看)` + feedbackSubject + `|` + feedbackSubject + `[您你](?:觉得|看))(?:怎么样|还?合适吗)(?:呢|啊)?$`)

// A generic offer can be cut at the comma before the invitation. Check
// the entire remaining draft so a condition, term or price stays open.
var quoteOfferLead = regexp.MustCompile(`^(?:嗯嗯?|好)?那?(?:您|你)(?:看|觉得)(?:这个|这份|这套)?(?:报价|价格|方案)还?合适的话`)

func courtesyInvitation(request, reply string) bool {
	ack := strings.TrimSuffix(strings.TrimSuffix(NormalizePhrase(request), "小翠儿"), "小翠")
	receipt := heardReceipt.MatchString(ack)
	if strings.ContainsAny(request, "？?") || (!receipt && !bareReply.MatchString(ack)) {
		return false
	}
	text := NormalizePhrase(reply)
	if receipt && bareReply.MatchString(text) {
		return true
	}
	text = strings.TrimPrefix(text, "好的")
	if receipt {
		if echo := receiptEcho.FindString(text); echo != "" {
			text = text[len(echo):]
			if text == "" || receiptClose.MatchString(text) {
				return true
			}
			text = strings.TrimPrefix(strings.TrimPrefix(text, "就好"), "就行")
		}
		if choiceInvitation.MatchString(text) {
			return true
		}
	}
	if lead := quoteOfferLead.FindString(text); lead != "" {
		tail := strings.TrimPrefix(text[len(lead):], "就")
		return strings.HasPrefix("可以直接投保", tail)
	}
	return emptyInvitation.MatchString(text) || quoteInvitation.MatchString(text) || quoteFeedback.MatchString(text)
}
