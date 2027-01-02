package duplex

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/chuanmingliu/golive/internal/tools"
)

// An ordinary reply can be generated while a completed quote is still in
// the delivery queue. lastResult is the previous callback until the queue
// drains. Never substitute it for a running or queued replacement.
func (e *Engine) speechQuote() (task *tools.Task, queued bool) {
	ts := e.tools
	if ts == nil || ts.quoteRevision != nil || len(ts.unresolvedQuoteRequests) != 0 {
		return nil, false
	}
	if e.pendingQuoteID() != "" {
		task = e.currentQuoteTask()
		if task == nil || ts.tasks[task.ID] != nil {
			return nil, false
		}
		return task, true
	}
	task = ts.lastResult
	if task == nil || task.Tool.Name != "quote_total" || task.Cancelled() || task.Result.Err != nil ||
		(ts.quoteTaskID != "" && (ts.quoteTaskID != task.ID || ts.quoteTaskRevision != ts.quoteRevisionSerial)) ||
		task.Request.QuotePlanVersion != e.quotePlanVersion("quote_total") {
		return nil, false
	}
	snap, v := e.memorySnapshot()
	if task.Request.MemoryVersion != v && !quoteResultMatchesMemory(task, snap) {
		return nil, false
	}
	return task, false
}

// Load facts only from a validated, single-plan CNY result. Do not invent
// limits for boolean choices or extract a base price from a comparison.
type quoteSpeechFacts struct {
	total  string
	limits map[string]string
	queued bool
	ready  bool
}

func speechFacts(task *tools.Task, queued bool) *quoteSpeechFacts {
	f := &quoteSpeechFacts{queued: queued}
	if task == nil || task.Cancelled() || task.Result.Err != nil || tools.ResultStatus(task.Result.Output) != "quote" {
		return f
	}
	f.ready = true
	f.total = recoverableQuoteTotal(task)
	if f.total == "" {
		return f
	}
	var opt rememberedQuoteOption
	if json.Unmarshal(task.Result.Output, &opt) != nil {
		return f
	}
	f.limits = make(map[string]string)
	for _, line := range opt.Lines {
		if line.Coverage == "" {
			continue
		}
		if _, exists := f.limits[line.Coverage]; exists || !amountChoice.MatchString(line.Choice) {
			f.limits[line.Coverage] = ""
			continue
		}
		f.limits[line.Coverage] = line.Choice
	}
	return f
}

var quotedLimitQuestion = regexp.MustCompile(`^(?:的)?(?:保额|额度|赔偿限额)(?:是|有|为)?(?:多少(?:钱|万|元)?|多大|呢)(?:啊|呢|呀)?$`)

// A detached limit is a property of the interrupted subject, never
// authority to change that coverage. Reuse the single-plan receipt checks.
func (e *Engine) splitLimitReply(t *Turn) string {
	if !e.opts.Cfg.Duplex.InterruptionRecovery || t.interruption == nil ||
		t.QuoteResult || t.resumePoint != nil || t.combined != nil || t.waitingAnswerFor != nil || t.waitingTask != "" ||
		e.obligations.ownsRetry(t.interruption) {
		return ""
	}
	tail := NormalizePhrase(t.Transcript)
	if (tail != "保额" && tail != "额度") || !splitQuestionTail(t.interruption, t.Transcript) {
		return ""
	}
	topic := NormalizePhrase(t.interruption.Request)
	if !topicArea.MatchString(topic) {
		return ""
	}
	name := strings.TrimSuffix(strings.TrimSuffix(topic, "儿"), "这块")
	return e.quotedLimitReply(name + "的" + tail + "是多少")
}

func (e *Engine) quotedLimitReply(text string) string {
	text = strings.TrimPrefix(NormalizePhrase(text), "那")
	if !strings.Contains(text, "额") {
		return ""
	}
	task, queued := e.speechQuote()
	if task == nil {
		return ""
	}
	for name, choice := range speechFacts(task, queued).limits {
		if choice != "" && strings.HasPrefix(text, name) && quotedLimitQuestion.MatchString(strings.TrimPrefix(text, name)) {
			return name + "的保额是" + choice + "。"
		}
	}
	return ""
}

// One observer per submitted task. The engine publishes an immutable result
// at completion so a stream started while calculating sees readiness without
// reading mutable tool state, calling the model again or waiting on the loop.
type quoteSpeechWait struct {
	id     string
	result atomic.Pointer[quoteSpeechFacts]
}

type quoteSpeechGuard struct {
	wait           *quoteSpeechWait
	facts          *quoteSpeechFacts
	proposal       string
	pending        string
	statusSent     bool
	awaitingChoice bool
	released       int
}

func (e *Engine) newQuoteSpeechGuard(turn *Turn) *quoteSpeechGuard {
	if !e.opts.Cfg.Duplex.QuoteInterruptionRecovery || e.tools == nil || turn == nil || turn.QuoteResult || (turn.Scripted && turn.resumePoint == nil && turn.combined == nil) ||
		turn.Readout != "" || !e.quoteConversation() {
		return nil
	}
	ts := e.tools
	g := &quoteSpeechGuard{awaitingChoice: ts.quoteRevision != nil}
	if m := proposedLimit.FindStringSubmatch(strings.TrimSpace(turn.Transcript)); m != nil {
		g.proposal = canonicalLiabilityAmount(m[1])
	} else {
		g.proposal = liabilityLimit(turn.Transcript)
	}
	if options := e.liabilityOptions(); g.proposal != "" && len(options) > 0 && !slices.Contains(options, g.proposal) {
		g.proposal = ""
	}
	if task, queued := e.speechQuote(); task != nil {
		if !queued && ts.quoteDelivery != nil && ts.quoteDelivery.task == task && len(ts.quoteDelivery.sections) > 0 && (ts.quoteDelivery.status == "interrupted" || ts.quoteDelivery.status == "pending") {
			// A structured comparison owns multiple totals, not one base amount.
			return nil
		}
		g.facts = speechFacts(task, queued)
	} else if id := e.pendingQuoteID(); id != "" && ts.tasks[id] != nil && e.currentQuoteTask() != nil {
		if ts.speechWait == nil || ts.speechWait.id != id {
			ts.speechWait = &quoteSpeechWait{id: id}
		}
		g.wait = ts.speechWait
	} else if ts.quoteRevision != nil || ts.quoteTaskID != "" || e.pendingQuoteID() != "" {
		// Expired, unsuccessful and unconfirmed results cannot authorize a
		// new price, even if a prior successful result survives in history.
		g.facts = &quoteSpeechFacts{}
	}
	if g.facts == nil && g.wait == nil && g.proposal == "" && !g.awaitingChoice {
		return nil
	}
	return g
}

var (
	quoteHistorical    = regexp.MustCompile(`上次|上回|上年|去年|上[一1](?:次|回|份|个)|原方案|原来|旧方案|之前|先前|旧保费|旧价格|不是|并非|并不|举例|例如|假设|比如`)
	quoteHypothetical  = regexp.MustCompile(`如果|假如|要是|想把|建议|考虑|假设|改成|换成|改为|调到`)
	quoteStatusTopic   = regexp.MustCompile(`报价|保费|方案|核算结果|价格|总价|核价`)
	quoteExplicitTotal = regexp.MustCompile(`总保费|总价|保费合计|整单保费|方案的?保费`)
	quoteComputing     = regexp.MustCompile(`(?:还在|正在|已经在)(?:为您|帮您|给您)?(?:重新)?(?:核算|计算|核价|报价|算)|(?:报价|保费|价格|结果).{0,6}(?:还没|尚未)(?:算好|出来|到|完成|返回)|还没出结果`)
	quoteArrived       = regexp.MustCompile(`(?:报价|保费|价格|结果).{0,5}(?:已经|已)?(?:算好|出来|到了|返回|核算好)了?`)
	quoteProposalClaim = regexp.MustCompile(`三者险?(?:保额)?(?:改成|换成|调到|按|改为)([0-9一二两三四五六七八九十百千]+万)`)
	quoteLineClaim     = regexp.MustCompile(`(?:的)?(?:保额|额度|赔偿限额)(?:是|有|为|为您保到)?([0-9０-９一二两三四五六七八九十百千零〇点.]+万)`)
	quotePriceClaim    = regexp.MustCompile(`(?:总保费|总价|总额|保费合计|整单保费|方案的?保费|总计|共计|合计|总共|一共|加起来)(?:是|要|为|算下来)?[：:]?(?:人民币|￥|¥)?([0-9０-９一二两三四五六七八九十百千万亿零〇点.]+(?:,[0-9]{3})*(?:[.][0-9]+)?(?:元|块)?(?:[0-9一二两三四五六七八九零〇]+角)?(?:[0-9一二两三四五六七八九零〇]+分)?)`)
	// Raw counterpart of quoteSpokenJiao. A single digit following 块
	// counts as tenths only at a clause boundary. Keep punctuation outside
	// the replacement span, including when one rune occupies several bytes.
	quoteRawSpokenJiao = regexp.MustCompile(`^([0-9０-９一二两三四五六七八九零〇])(?:$|[。，！？；,;!?\n])`)
)

// A draft is not a submitted quote. Only replace an unconditional first-person
// promise, never a condition, an explanation or the caller's own question.
var repriceLead = regexp.MustCompile(`^我(?:$|这|就|给|帮|为|先|按|算|报|计|核|重|马|现)`)
var prematureReprice = regexp.MustCompile(`^(?:我|我这边)(?:就|先|马上|现在)?(?:按这个|按这份方案)?(?:给您|帮您|为您)?(?:重新)?(?:算|核算|计算|报)(?:一?下|个)?(?:总价|价格|总保费|保费|报价)(?:了|吧)?[。！!，, ]*$`)

func (g *quoteSpeechGuard) status(text string) string {
	if g.statusSent {
		return ""
	}
	g.statusSent = true
	return text
}

// Only claims about the current quote are eligible. Examples, old prices,
// proposed edits and limits are not interchangeable with a current total.
func (g *quoteSpeechGuard) clause(text string) string {
	if g.proposal != "" {
		if m := quoteProposalClaim.FindStringSubmatchIndex(text); m != nil && canonicalLiabilityAmount(text[m[2]:m[3]]) != g.proposal {
			return text[:m[2]] + g.proposal + text[m[3]:]
		}
	}
	if g.awaitingChoice && g.wait == nil && prematureReprice.MatchString(text) {
		return g.status("确认方案后就能重新核价。")
	}
	f := g.facts
	if g.wait != nil {
		f = g.wait.result.Load()
	}
	if f == nil && g.wait == nil {
		return text
	}
	if quoteHistorical.MatchString(text) {
		return text
	}
	pending := quoteComputing.MatchString(text) && quoteStatusTopic.MatchString(text)
	ready := quoteArrived.MatchString(text) && quoteStatusTopic.MatchString(text)
	if f != nil && f.ready && f.queued && pending {
		return g.status("报价结果到了。")
	}
	if f == nil && ready && !pending {
		return g.status("报价还在核算。")
	}
	if f != nil && !f.ready && (pending || ready) {
		return g.status("这份报价还需要核实。")
	}
	if otherMoneyRole.MatchString(text) && !quoteExplicitTotal.MatchString(text) {
		return text
	}
	if f != nil && len(f.limits) > 0 && !quoteHypothetical.MatchString(text) {
		if m := quoteLineClaim.FindStringSubmatchIndex(text); m != nil {
			for name, choice := range f.limits {
				if choice != "" && strings.HasSuffix(text[:m[0]], name) {
					if g.proposal != "" && name == "三者险" {
						choice = g.proposal
					}
					return text[:m[2]] + choice + text[m[3]:]
				}
			}
		}
	}
	m := quotePriceClaim.FindStringSubmatchIndex(text)
	if m == nil || !quoteExplicitTotal.MatchString(text) && !quoteStatusTopic.MatchString(text) {
		return text
	}
	// Exclude non-price counts, such as 一共三项 and 总共三百万保额.
	raw := text[m[2]:m[3]]
	if strings.HasPrefix(text[m[3]:], "的") || !strings.ContainsAny(raw, "元块") && (!quoteAmountEnd.MatchString(text[m[3]:]) || strings.HasSuffix(raw, "万")) {
		return text
	}
	if f == nil {
		return g.status("报价还在核算。")
	}
	if !f.ready {
		return g.status("这份报价还需要核实。")
	}
	// A queued callback owns its price and playback receipt. Do not put
	// another amount in front of it, even if an old price happens to match.
	if f.queued {
		return g.status("报价结果到了。")
	}
	if g.proposal != "" {
		return g.status("调整后的价格需要重新核算。")
	}
	end := m[3]
	if strings.HasSuffix(raw, "块") {
		if tail := quoteRawSpokenJiao.FindStringSubmatchIndex(text[end:]); tail != nil {
			end += tail[3]
		}
	}
	if f.total != "" && !containsQuoteTotal(text[m[0]:end], f.total) {
		return text[:m[2]] + f.total + "元" + text[end:]
	}
	return text
}

// Only retain potential price, status or coverage claims. Other
// answers start streaming straight away. Keep the spoken prefix for context
// in case a later delta introduces a number or qualifies its meaning.
var quoteSpeechRisk = regexp.MustCompile(`报价|保费|价格|总价|合计|总额|额度|限额|保额|核价|核算|正在|还在|算好|三者险?(?:保额)?(?:改|调|换|按)|[总报保价合额限核还正算改调换按]$`)

func (g *quoteSpeechGuard) push(text string, final bool) string {
	if g == nil {
		return text
	}
	text = g.pending + text
	var b strings.Builder
	start := 0
	finish := func(clause string) {
		tail := g.clause(clause)
		if g.released > 0 {
			if suffix, ok := strings.CutPrefix(tail, clause[:g.released]); ok {
				tail = suffix
			} else if tail != "" {
				b.WriteString("，")
			}
			g.released = 0
		}
		b.WriteString(tail)
	}
	for i, r := range text {
		if i < g.released || !strings.ContainsRune("，,。！？；!?;\n", r) {
			continue
		}
		// Never cut through a grouped monetary number.
		if r == ',' && i > 0 && text[i-1] >= '0' && text[i-1] <= '9' &&
			(i+1 == len(text) && !final || i+1 < len(text) && text[i+1] >= '0' && text[i+1] <= '9') {
			continue
		}
		end := i + len(string(r))
		finish(text[start:end])
		start = end
	}
	g.pending = text[start:]
	if final && g.pending != "" {
		finish(g.pending)
		g.pending = ""
	} else if !quoteSpeechRisk.MatchString(g.pending) && !(g.awaitingChoice && repriceLead.MatchString(g.pending)) {
		b.WriteString(g.pending[g.released:])
		g.released = len(g.pending)
	}
	return b.String()
}

// Combined answers have fixed clause boundaries and receipt owners. Fall
// back to individual answers if correcting a claim would change those spans.
func (g *quoteSpeechGuard) safeCombined(text string) bool {
	if g == nil {
		return true
	}
	probe := *g
	return probe.push(text, true) == text
}
