package duplex

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"github.com/chuanmingliu/golive/internal/provider"
)

// Stable instructions belong in the cached system prefix. Keep the reminder
// after the history short and specific to what the caller just asked.
const quoteConversationStyle = "电话交流规则优先于营销话术：根据对方刚说的话直接作答，短问题通常一句说完，不逐轮加应答词或反问。用户连续追问时沿用上文，省略重复背景。听不懂的词结合上下文简短确认，别猜品牌或擅自改方案。用户询问保障、理赔、价格时只答所问，不附加推销。仅在用户主动问操作或需要帮助查看时才讲微信、链接、车牌输入和页面步骤；用户拒绝后等其主动要求。保留必要的确认、报价回告和中断续答，用自然的衔接，不复述已讲完的部分。 只说听到了、明白或要记一下时，沿用当前话题，不要启动销售流程。用户要比较价格时，按工具规定用 configs 保留所问的各方案，遵守后续确认流程。仅根据工具返回的同口径价格回答，先说差额再说对应方案；等待结果时先回答独立问题。"

func quoteReplyNote(messages []provider.Message) string {
	const direct = "直接回答，省略开场词。有未完的解释就接着补完。不引导操作，不提报价页面。客户表示听懂时简短收住；接听确认后把话头交给对方。"
	note := direct
	latest := true
	for i := len(messages) - 1; i >= 0; i-- {
		m := messages[i]
		if m.Role != provider.RoleUser {
			continue
		}
		text := NormalizePhrase(m.Content)
		if latest {
			latest = false
			if checkoutQuestion(text) {
				note = "直接说明客户自己如何投保或付款，按已知流程说清下一步。不要假设已发送链接，不承诺代办或发送，不邀请加好友，不把询问步骤当成添加微信的同意。有未完的解释就接着补完。"
				if channelRefusal.MatchString(text) {
					note += "只说明核对、提交和付款流程，不提微信、链接或页面。"
				}
			}
			if strings.Contains(text, "差多少") || strings.Contains(text, "差额") || strings.Contains(text, "差价") || strings.Contains(text, "比较") || strings.Contains(text, "对比") {
				note += "比较保费不改变已选方案。若客户已明确确认待比较范围，按工具要求提交该比较，不重复问还改什么。范围不清时只核对缺少的信息。"
			}
		}
		if strings.Contains(text, "不看微信") || strings.Contains(text, "微信先不看") || strings.Contains(text, "不用介绍链接") || strings.Contains(text, "电话里问") || strings.Contains(text, "电话里聊") || strings.Contains(text, "没空看微信") {
			return note + "客户已选择电话沟通，除非主动询问，不提微信、链接或小程序。"
		}
	}
	return note
}

// Only whole utterances count. A caller can start with "I'll wait" and
// finish with a change, a cancellation or a separate question.
var waitingForQuote = regexp.MustCompile(`^(?:嗯嗯?|好(?:的|吧)?|行|那|可以)*(?:我(?:就|先)?等(?:你|您)?(?:着|一下|结果|报价|一会儿)?|(?:报价|保费|结果)?(?:算好|出来|好|算完)(?:了吗|没|没有)|(?:请问)?(?:你|您)(?:报价|保费|结果)?(?:算好|算完|核算好|核算完)(?:了吗|没|没有)|还要等多久)(?:啊|呢|吧|哈)?$`)

// A caller may omit 我. Require a listener or an explicit result after 等;
// bare 等一下 is a pause command, not permission to keep reading.
var quoteWaitAck = regexp.MustCompile(`^(?:嗯|好(?:的|吧)?|行|那|可以)*(?:我(?:就|先)?)?等(?:(?:您|你)(?:的?(?:报价|结果|报个价|报价格))?|报价|结果)(?:啊|呢|吧|哈)?$`)

// Waiting for an existing callback does not ask for a new calculation.
// A stated number of prices must agree with the submitted comparison.
var waitForDelivery = regexp.MustCompile(`^(?:嗯|好(?:的|吧)?|行|那|可以)*(?:(?:我(?:就|先)?)?等(?:你|您)(?:给我|帮我)?(?:报|说|告诉我)(?:一下)?(?:这)?(?:([两二三四五六七八九2-9])(?:个|档|份)的?)?(?:价格|报价|结果|保费|总价)|(?:你|您)?(?:算好|算完|核算好)(?:了|后|以后)?(?:就|再)?(?:告诉我|通知我|跟我说|报给?我)(?:一声|一下|结果|价格)?)(?:啊|呢|吧|哈)?$`)

func (e *Engine) quoteWaitTask(text string) string {
	// "Go ahead and read it" while an already-confirmed plan is
	// pricing belongs to that task. Do not let a second generated
	// readback get in front of a result arriving during recognition.
	if e.awaitingPricePermission(text) {
		return e.tools.quoteTaskID
	}
	text = NormalizePhrase(text)
	wait := waitForDelivery.FindStringSubmatch(text)
	if wait == nil && !waitingForQuote.MatchString(text) && !quoteWaitAck.MatchString(text) {
		return ""
	}
	task := e.currentQuoteTask()
	if task == nil {
		return ""
	}
	if wait != nil && wait[1] != "" {
		var request struct{ Configs []json.RawMessage }
		if json.Unmarshal(task.Request.Arguments, &request) != nil {
			return ""
		}
		count := len(request.Configs)
		if count < 2 || count > 9 || (wait[1] != strconv.Itoa(count) && wait[1] != string([]rune("零一二三四五六七八九")[count]) && !(count == 2 && wait[1] == "两")) {
			return ""
		}
	}
	return task.ID
}

func (e *Engine) waitingQuoteID(turn *Turn) string {
	if turn == nil || e.tools == nil {
		return ""
	}
	if id := e.quoteWaitTask(turn.Transcript); id != "" {
		return id
	}
	return e.repeatedTotalTask(turn.Transcript)
}

func (e *Engine) pendingQuoteID() string {
	if e.tools == nil {
		return ""
	}
	id := e.tools.latest["quote_total"]
	if task := e.tools.tasks[id]; task != nil && !task.Cancelled() {
		return id
	}
	// onTaskDone clears latest while the result waits for a speech gap.
	id = e.tools.recent["quote_total"].id
	for _, delivery := range e.tools.deliveries {
		if delivery.task != nil && delivery.task.ID == id && !delivery.task.Cancelled() {
			return id
		}
	}
	return ""
}

// Read this on the engine loop. Do not borrow the LLM's interpretation of
// an earlier price when a different calculation is still in progress.
func (e *Engine) quoteStatusReply(turn *Turn) string {
	if turn == nil || (turn.interruption != nil && !turn.separateRecovery) {
		return ""
	}
	id := e.waitingQuoteID(turn)
	if id != "" && e.tools.tasks[id] != nil {
		if task := e.tools.tasks[id]; task != nil && task.Request.MemoryVersion > 0 && e.tools.lastResult != nil {
			return "这次的结果还没出来，我在等回信。"
		}
		if prev := e.lastCommitted; prev != nil && prev != turn && waitingForQuote.MatchString(NormalizePhrase(prev.Transcript)) {
			return "还没出结果，我帮您盯着。"
		}
		return "这笔报价还在核算，出来我就告诉您。"
	}
	return ""
}

// A short acknowledgement can arrive as its own ASR final before "I'll wait".
// It must not restart live work. It is not itself a request for a status update.
func (e *Engine) reusableQuoteID(turn *Turn) string {
	if id := e.waitingQuoteID(turn); id != "" {
		return id
	}
	if turn == nil || e.tools == nil || turn.interruption != nil || e.tools.quoteRevision != nil {
		return ""
	}
	switch NormalizePhrase(turn.Transcript) {
	case "好的", "嗯", "好", "嗯嗯":
		id := e.tools.latest["quote_total"]
		if task := e.tools.tasks[id]; task != nil && !task.Cancelled() {
			return id
		}
	}
	return ""
}
