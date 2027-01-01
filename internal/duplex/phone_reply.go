package duplex

import (
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const socialPitch = "微信|企微|链接|服务通知|先操作|扫一扫|添加好友|扫码|加微|加好友"

var channelWords = regexp.MustCompile("(?i)" + socialPitch + "|小程序|点开|页面|APP")
var documentPitch = regexp.MustCompile("(?i)" + socialPitch + "|报价(?:页面|小程序|APP)")
var channelRefusal = regexp.MustCompile("不想|不看|不用|不要|别发|先别|别加|不加|不方便|没空|电话里|直接说|只问|不点")
var channelRequest = regexp.MustCompile("怎么查看|怎么查(?:询|到)?(?:啊|呢|呀)?$|在哪(?:儿|里)?(?:能|可以)?(?:查|改|看)|哪(?:儿|里)(?:能|可以)?(?:查|改)|怎么操作|哪里看|在哪看|发给我|发我|怎么打开|找不到|没收到|怎么加")

// A request for instructions on obtaining a document permits the relevant
// self-service steps. Asking whether a document is available does not.
const documentName = "(?:发票|保单|凭证|收据)"
const documentHow = "(?:怎么|怎样|如何|[在从去]?哪[儿里]?)(?:能|可以|才能|自行)?(?:开具?|补开|重开|申请|下载|打印|补打|获取|领取|拿到|补办)"

var documentProcedure = regexp.MustCompile(documentName + ".{0,6}" + documentHow + "|" + documentHow + ".{0,6}" + documentName)

// Snapshot the caller's intent before prompt rendering. System instructions
// and a previous sales suggestion are not requests from the caller.
func blockChannelPitch(input string) bool {
	text := NormalizePhrase(input)
	if channelRefusal.MatchString(text) || claimQuestion(text) || checkoutQuestion(text) || checkoutDecline.MatchString(text) {
		return true
	}
	if documentProcedure.MatchString(text) && !documentPitch.MatchString(text) {
		return true // keep filtering unrelated promotions, including after app instructions
	}
	return !(channelWords.MatchString(text) || channelRequest.MatchString(text))
}

// Hold a possible navigation clause before it reaches speech, history or
// recovery. Keep a leading acknowledgement with its clause so removing a
// pitch cannot leave the caller with only "好的，".
type phoneReply struct {
	markup          dsmlGuard
	claimRequest    string
	claimNavigation bool
	comparison      *spokenComparison
	enabled         bool
	document        bool
	purchase        bool // explicit question about how to place an order
	checkout        bool // self-service steps still allowed in this sentence
	previous        string
	checkoutUsed    [len(checkoutHelp)]bool
	clarified       bool
	pending         string
	lead            string
	conditional     bool
	sent            bool
	stopped         bool
	afterClause     bool
}

func newPhoneReply(enabled bool, input string) phoneReply {
	f := phoneReply{enabled: enabled}
	if enabled {
		text := NormalizePhrase(input)
		f.comparison = simpleSpokenComparison(input)
		if claimQuestion(text) {
			f.claimRequest = text
			f.claimNavigation = !channelRefusal.MatchString(text)
		}
		f.purchase = checkoutQuestion(text)
		f.checkout = f.purchase && !channelRefusal.MatchString(text)
		f.document = !channelRefusal.MatchString(text) && documentProcedure.MatchString(text)
	}
	return f
}

// Hold document subjects while deciding whether the rest of their clause
// can be spoken. Release unrelated words such as 保额 on the second rune.
var documentLead = regexp.MustCompile("^(?:电$|电子|发$|发票|保$|保单|凭$|凭证|收据)")
var bareDocument = regexp.MustCompile("^(?:电子|纸质)?" + documentName + "$")

var channelLead = regexp.MustCompile(`^(假|若|要|承|投|A|a|您|你|那|可|在|打|点|看|我|这|咱|方|先|直|通|稍|如|请|报|加|进|去|手|有|也|然|到|按|收|还|让|从|现|扫|服|链|企|微|小|具|最|以|页|好|嗯|行|明|知|是|对)`)
var dependentLead = regexp.MustCompile("^(?:那|您|你|咱们|这边|嗯)*(?:要是|如果|假如|若是|若想)")
var bareReply = regexp.MustCompile(`^(嗯嗯?|好[的吧嘞呀啊咧啦哒]?|没问题|行|对|明白了?|知道了|是的|可以)+$`)
var rejoined = regexp.MustCompile(`^(嗯|我|还|在的|在听|能听见|听得见)+$`)

func (f *phoneReply) push(text string, final bool) string {
	// Internal model markup must never reach speech, even when the caller
	// explicitly requested navigation and the channel filter is disabled.
	text = f.markup.push(text, final)
	if !f.enabled {
		// Forward every delta immediately. Keep only a short copy so a
		// split acknowledgment ("没" + "问题") can be checked at EOF.
		if !f.sent {
			if len(f.lead)+len(text) > 96 {
				f.sent = true
			} else {
				f.lead += text
			}
		}
		return text
	}
	if f.stopped {
		return ""
	}
	var out strings.Builder
	for _, r := range text {
		f.pending += string(r)
		if ((f.purchase || f.claimRequest != "") && (checkoutPitch.MatchString(f.pending) || emptyInvitation.MatchString(f.pending))) ||
			(f.claimRequest != "" && (documentPitch.MatchString(f.pending) || claimPromotion.MatchString(f.pending))) ||
			(!f.checkout && !f.claimNavigation && channelWords.MatchString(f.pending) && (!f.document || documentPitch.MatchString(f.pending))) {
			f.pending = ""
			f.stopped = true
			break
		}
		boundary := strings.ContainsRune("，。！？；：,!?;\n", r)
		if f.comparison != nil && f.comparison.repeats(r, boundary) {
			f.stopped = true
			f.pending = ""
			break
		}
		// After the first clause the synthesizer can already be playing.
		// Buffer the next clause across deltas so an app name late in a
		// sentence cannot slip out in separate chunks.
		holdClause := (f.afterClause || f.purchase || f.claimRequest != "" || f.lead != "") && len(f.pending) < 144
		holdLead := len(f.pending) < 48 && (channelLead.MatchString(f.pending) || documentLead.MatchString(f.pending))
		if !boundary && (holdClause || holdLead) {
			continue
		}
		if boundary && f.claimEcho(f.pending) {
			f.pending = ""
			continue
		}
		navigation := f.purchase && boundary && checkoutNavigation.MatchString(NormalizePhrase(f.pending))
		if !navigation && strings.ContainsRune("。！？；!?;\n", r) && !bareReply.MatchString(NormalizePhrase(f.pending)) {
			f.document, f.checkout, f.claimNavigation = false, false, false
		}
		// An introductory condition has no independent meaning if its
		// consequence is removed. Keep it attached to the next clause.
		conditional := strings.ContainsRune("，,:：", r) && dependentLead.MatchString(strings.TrimSpace(f.pending))
		if conditional || navigation {
			f.lead += f.pending
			f.conditional = true
		} else if !f.sent && boundary && bareReply.MatchString(NormalizePhrase(f.pending)) {
			if f.lead == "" {
				f.lead = f.pending
			}
		} else if !f.sent && boundary && bareDocument.MatchString(NormalizePhrase(f.pending)) {
			f.lead += f.pending
		} else {
			out.WriteString(f.lead)
			out.WriteString(f.pending)
			f.lead, f.conditional = "", false
			f.sent = true
			f.afterClause = boundary
		}
		f.pending = ""
	}
	if final && (f.claimEcho(f.pending) || (f.purchase && checkoutNavigation.MatchString(NormalizePhrase(f.pending)))) {
		f.stopped = true
	}
	if final && f.conditional && NormalizePhrase(f.pending) == "" {
		// Generation can stop right after a comma, including on tool use.
		f.stopped = true
	}
	if final && !f.stopped {
		out.WriteString(f.lead)
		out.WriteString(f.pending)
		f.lead, f.pending = "", ""
	}
	return out.String()
}

// A blocked sales-only response should still return the floor. A pending
// tool call or an existing readout already owns its own reply.
func (f *phoneReply) finish(input string, needsReply bool) string {
	tail := f.push("", true)
	if f.markup.blocked {
		f.stopped = true
		if !f.enabled && !f.sent {
			spoken := NormalizePhrase(f.lead)
			if spoken == "" || bareReply.MatchString(spoken) {
				f.clarified = true
				if needsReply {
					return "刚才没答好，您能再说一遍您的问题吗？"
				}
			}
			return tail
		}
		if !f.sent {
			// The channel filter may still have a safe, unpunctuated clause.
			// Keep it, but do not mark a control-only response as answered.
			if strings.TrimSpace(tail) != "" && !bareReply.MatchString(NormalizePhrase(tail)) {
				return tail
			}
			tail = ""
			f.clarified = true
		}
	}
	if !f.enabled || f.sent || !needsReply {
		return tail
	}
	if f.claimRequest != "" && (f.stopped || bareReply.MatchString(NormalizePhrase(tail))) {
		return f.claimFallback()
	}
	if f.stopped || (rejoined.MatchString(NormalizePhrase(input)) && bareReply.MatchString(NormalizePhrase(tail))) ||
		(f.purchase && (tail == "" || bareReply.MatchString(NormalizePhrase(tail)))) {
		return f.fallback(input)
	}
	return tail
}

// During the early ASR round trip, a settled, complete hypothesis can already
// start speculative work. The existing final match still gates all playback.
func (r *asrRun) notePreview(text string, now time.Time) {
	if r.previewText != text {
		r.previewText, r.previewAt = text, now
	}
}

// A late partial can start preparation, but the next utterance is
// not confirmation of new words missing from the regular hypothesis.
func (r *asrRun) onlyPreview(text string) bool {
	return r != nil && !r.finalSeen && r.previewText != "" &&
		sameWords(text, r.previewText) && !sameWords(text, r.lastText)
}

func (r *asrRun) preparationText(now time.Time, quietMS float64) string {
	text, since := r.lastText, r.changedAt
	if r.previewText != "" {
		text, since = r.previewText, r.previewAt
	}
	if since.IsZero() || selectionInProgress(text) {
		return ""
	}
	if completeQuestion.MatchString(text) ||
		(now.Sub(since) >= 40*time.Millisecond && quietMS >= 40 && fillerThoughtComplete(text)) {
		return text
	}
	return ""
}

func (e *Engine) speculatePendingFinal(run *asrRun, now time.Time) {
	if run == nil || !e.quoteConversation() {
		return
	}
	// No early audio or execution. Normal final matching must still
	// confirm the prepared answer, or discard it and start again.
	if text := run.preparationText(now, e.vad.TrailingSilenceMS()); text != "" {
		e.speculateOnFinal(text)
	}
}

var completeQuestion = regexp.MustCompile(`(?:吗|呢|多少|多少钱|是什么|什么意思|怎么办|怎么处理|怎么赔|怎么算|多久)[啊呀哦]?[？?。]?$|[？?]$`)

// For a simple two-subject comparison, an answer can restart both
// definitions while the second one is still being synthesized. Block a
// new definition of the same subject only after a complete sentence
// covered both names with distinct predicates. Let unrelated text pass.
var briefComparison = regexp.MustCompile(`^(?:请|麻烦)?(?:顺便)?(?:给我)?(?:讲讲|说说|解释一下|介绍一下)?([\p{Han}]{2,10}?)[跟和与]([\p{Han}]{2,10}?)(?:有什么区别|有什么不同|有何区别|的区别是什么|的区别)[呢啊吗]?$`)
var comparisonFact = regexp.MustCompile(`^(?:则|主要|通常|一般)?[\p{Han}]{0,2}(?:是|指|用来|负责|表示|用于|代表|能|会|可以|管|保障|保护|作用|保|赔)[\p{Han}]{2,}$`)

type spokenComparison struct {
	answered bool
	subjects [2]string
	stated   [2]bool
	clause   string
}

func simpleSpokenComparison(input string) *spokenComparison {
	// A tool request and its side question can be a single ASR final.
	// Only inspect the explanation for repeats. The task owns its result.
	if split := sideQuestion.FindStringIndex(input); split != nil && !explanationCue.MatchString(input[:split[0]]) {
		input = strings.TrimSpace(input[split[1]:])
	}
	if strings.ContainsAny(strings.TrimRight(input, "。？！?! "), "。？！?!；;") {
		return nil
	}
	m := briefComparison.FindStringSubmatch(NormalizePhrase(input))
	if m == nil || m[1] == m[2] || strings.ContainsAny(m[1]+m[2], "和与跟") || separateIntent.MatchString(m[1]+m[2]) {
		return nil
	}
	return &spokenComparison{subjects: [2]string{m[1], m[2]}}
}

func (c *spokenComparison) repeats(r rune, boundary bool) bool {
	if !boundary {
		if len(c.clause) < 240 {
			c.clause += string(r)
		}
		return false
	}
	clause := strings.TrimLeft(NormalizePhrase(c.clause), "而")
	c.clause = ""
	wasAnswered := c.answered
	if i := c.definedSubject(clause); i >= 0 {
		if wasAnswered {
			return true
		}
		c.stated[i] = true
	}
	c.answered = r == '。' && c.stated[0] && c.stated[1]
	if wasAnswered {
		c.stated = [2]bool{}
		c.answered = false
	}
	return false
}

// The normal segmenter can join several sentences to avoid TTS gaps.
// On a comparison this makes a completed definition and an unfinished
// example share a single playback receipt. Insert at most two boundaries,
// using the actual subjects from the question, not a duration estimate.
func (c *spokenComparison) boundaries(text string) []int {
	var ends []int
	begin := 0
	for i, r := range text {
		if !strings.ContainsRune("。；，：,;:!?！？", r) {
			continue
		}
		clause := strings.TrimPrefix(NormalizePhrase(text[begin:i]), "而")
		begin = i + utf8.RuneLen(r)
		if k := c.definedSubject(clause); k >= 0 && !c.stated[k] {
			c.stated[k] = true
			ends = append(ends, begin)
		}
	}
	return ends
}

func (c *spokenComparison) definedSubject(clause string) int {
	for i, subject := range c.subjects {
		detail, ok := strings.CutPrefix(clause, subject)
		if ok && !strings.Contains(detail, c.subjects[1-i]) && comparisonFact.MatchString(detail) {
			return i
		}
	}
	return -1
}

// Only a complete playback receipt can retire both sides. Neither the
// current segment nor the model's draft is evidence of delivery.
func comparisonHeard(request, completed string) bool {
	if completed == "" {
		return false
	}
	c := simpleSpokenComparison(request)
	return c != nil && len(c.boundaries(completed)) == 2
}
