package duplex

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/chuanmingliu/golive/internal/tools"
)

// A repeated request for the total of one specific limit is not a new
// adjustment. Require the whole utterance, so a correction, comparison,
// additional coverage or independent question still gets its own turn.
var repeatPlanTotal = regexp.MustCompile(
	`^(?:嗯|好|那|请|麻烦|你|您|帮我|给我|我想问|我问的是|我说|先|再|就|直接|按|算|报|查|说|看看|一下|下|个)*` +
		`(?:三者险?|第三者责任险)?(?:保额)?(` + unambiguousLimit + `)` +
		`(?:的)?(?:这档|这一档|这份|方案|整单)?(?:的)?(?:总价|总保费|保费合计)(?:是|要)?(?:多少(?:钱)?|算好了吗|出来了吗)?(?:啊|呢|吧|呀)?$`)

// An unqualified request to report the price refers to the current operation.
// Require a price noun, not just "报一下" or "多少钱" after a split topic.
var shortPriceRequest = regexp.MustCompile(
	`^(?:嗯|好(?:的|吧)?|行|那|请|麻烦|你|您|帮我|给我|先|就|直接|我说|我问的是)*` +
		`(?:按(?:这个|这份|刚才的)(?:方案)?(?:重新|再)?)?(?:(?:报|算|查|说)(?:一下|下|个)?(?:价|价格|总价|保费|总保费)|报价(?:一下|下)?|(?:报价|总价|总保费)(?:是多少|多少|多少钱|是多少钱|呢))` +
		`(?:啊|吧|呀|呢|就行)?$`)

var totalSeparators = strings.NewReplacer("，", "", ",", "", " ", "")

// Use the immutable inputs of the current operation, never the previous
// quote, a recalled price, or the model's description of what's running.
func (e *Engine) currentQuoteTask() *tools.Task {
	ts := e.tools
	id := e.pendingQuoteID()
	if id == "" || ts.quoteRevision != nil || ts.quoteTaskRevision != ts.quoteRevisionSerial || (ts.quoteTaskID != "" && ts.quoteTaskID != id) || len(ts.unresolvedQuoteRequests) != 0 {
		return nil
	}
	task := ts.tasks[id]
	if task == nil {
		if !e.hasQueuedQuoteResult(id) {
			return nil
		}
		for _, d := range ts.deliveries {
			if d.task != nil && d.task.ID == id {
				task = d.task
				break
			}
		}
	}
	if task == nil || task.Tool.Name != "quote_total" || task.Request.QuotePlanVersion != e.quotePlanVersion("quote_total") || task.Request.QuoteBaseDefault != ts.quoteBaseDefault {
		return nil
	}
	memory, version := e.memorySnapshot()
	if task.Request.MemoryVersion != version && !quoteInputsUnchanged(task, memory) {
		return nil
	}
	return task
}

// A named plan is more specific than "what's the total?". An empty
// dispatch can inherit edits from memory. A comparison is not a revision
// to one plan. Only join the exact scope of the in-flight request.
var afterChangeTotal = regexp.MustCompile(`^(?:那)?(?:改完|改好|改了以后|调整后)(?:的)?(?:总价|总保费)(?:是)?多少(?:钱)?(?:呀|呢|啊)?$`)

func (e *Engine) pendingPlanTotal(text string) string {
	saved := strings.Contains(text, "默认方案") && initialPriceRequest.MatchString(text)
	if !saved && !afterChangeTotal.MatchString(text) {
		return ""
	}
	task := e.currentQuoteTask()
	if task == nil {
		return ""
	}
	req := task.Request
	var args map[string]json.RawMessage
	if json.Unmarshal(req.Arguments, &args) != nil || args == nil {
		return ""
	}
	if saved {
		var memory struct{ Quote map[string]any }
		if len(args) != 0 || e.hasQuotedSelection() || req.QuoteBaseDefault ||
			(len(req.Memory) != 0 && (json.Unmarshal(req.Memory, &memory) != nil || len(memory.Quote) != 0)) {
			return ""
		}
	} else {
		var delta map[string]any
		if len(args) != 1 || json.Unmarshal(args["config"], &delta) != nil || len(delta) == 0 {
			return ""
		}
	}
	return task.ID
}

func (e *Engine) repeatedTotalTask(text string) string {
	if !strings.Contains(text, "万") {
		normalized := NormalizePhrase(text)
		if shortPriceRequest.MatchString(normalized) {
			if task := e.currentQuoteTask(); task != nil {
				return task.ID
			}
		}
		return e.pendingPlanTotal(normalized)
	}
	text = strings.TrimSpace(strings.TrimRight(text, "。！!？? "))
	match := repeatPlanTotal.FindStringSubmatch(totalSeparators.Replace(text))
	if match == nil {
		return ""
	}
	task := e.currentQuoteTask()
	if task == nil {
		return ""
	}
	var args struct {
		Config          map[string]any
		Configs         []json.RawMessage
		CompareCoverage string `json:"compare_coverage"`
	}
	if json.Unmarshal(task.Request.Arguments, &args) != nil || len(args.Configs) > 0 || args.CompareCoverage != "" {
		return ""
	}
	limit, explicit := args.Config["三者险"]
	if !explicit {
		var saved struct{ Quote map[string]any }
		if json.Unmarshal(task.Request.Memory, &saved) != nil {
			return ""
		}
		limit = saved.Quote["三者险"]
	}
	if limit != canonicalLiabilityAmount(match[1]) {
		return ""
	}
	return task.ID
}

// A price-only wait can be interrupted before the final ASR turn or before
// the quote result is queued. Never let such a checkpoint outrank its own
// callback. Keep other questions and any response already being spoken.
func (e *Engine) retireRepeatedTotals() {
	q := &e.obligations
	if len(q.stack) == 0 || e.pendingQuoteID() == "" {
		return
	}
	kept := q.stack[:0]
	for _, o := range q.stack {
		if o.owner == nil {
			if id := e.repeatedTotalTask(o.checkpoint.Request); id != "" {
				e.log.Info("quote: callback owns interrupted total request", "task", id, "source", o.checkpoint.ItemID)
				continue
			}
		}
		kept = append(kept, o)
	}
	q.stack = kept
}

func (e *Engine) repeatPriceReply(turn *Turn) string {
	id := e.repeatedTotalTask(turn.originalRequest())
	if id == "" && turn.interruption == nil && turn.questionPrefix == "" && e.awaitingPricePermission(turn.Transcript) {
		id = e.tools.quoteTaskID
	}
	if id == "" && quoteWaitAck.MatchString(NormalizePhrase(turn.originalRequest())) {
		id = e.quoteWaitTask(turn.originalRequest())
	}
	if id == "" || (turn.waitingTask != "" && turn.waitingTask != id) {
		return ""
	}
	turn.ackOnly = true // An interrupted wait must never become a second answer.
	if e.tools.tasks[id] == nil {
		return "报价结果到了。"
	}
	return "报价还在核算。"
}
