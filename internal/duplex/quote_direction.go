package duplex

import (
	"regexp"
	"strings"
)

// Formatting directions can arrive as separate ASR finals while the same
// quote is running. They belong to the result, not a new pricing request.
const (
	quoteReadyClause    = `(?:等)?(?:报价|保费|结果)?(?:出来|算完|算好|好了)(?:了|以后|后|之后)?(?:先)?(?:说|告诉|通知|提醒|跟我说)(?:我|一声|一下|我一声|一声我)?(?:报价|结果)?(?:算好了|出来了|好了)?[啊吧哈]?`
	quoteCoverageClause = `(?:然后|接着|再|先|还要|也)?(?:跟我|给我)?(?:说说?|讲讲?|介绍|告诉我)(?:一下|下)?(?:这个|这份)?(?:方案)?(?:的)?(?:保障范围|保哪些|保什么|包含哪些险种|有哪些保障|险种明细)[啊吧哈]?`
	quoteTotalClause    = `(?:最后|然后|再|接着)(?:再)?(?:跟我|给我)?(?:说|报|告诉我)(?:一下|下)?(?:总价|合计|总保费|价格|多少钱)[啊吧哈]?`
)

var (
	quoteReadyDirection    = regexp.MustCompile("^" + quoteReadyClause + "$")
	quoteCoverageDirection = regexp.MustCompile("^" + quoteCoverageClause + "$")
	quoteTotalDirection    = regexp.MustCompile("^" + quoteTotalClause + "$")
	// The ASR can insert a comma anywhere, including inside a single
	// direction. Match the entire normalized utterance against the same
	// grammar so an intervening question or plan change still passes through.
	quoteSequence = regexp.MustCompile("^(?:" + quoteReadyClause + "|" + quoteCoverageClause + "|" + quoteTotalClause + "){2,}$")
)

func quoteDirection(text string) string {
	switch text := NormalizePhrase(text); {
	case quoteReadyDirection.MatchString(text):
		return "收到结果我就告诉您。"
	case quoteCoverageDirection.MatchString(text):
		return "好，我会把保障范围讲清楚。"
	case quoteTotalDirection.MatchString(text):
		return "行，最后说总价。"
	case quoteSequence.MatchString(text):
		return "好，我按您说的顺序来。"
	}
	return ""
}

func (e *Engine) pendingQuoteDirection(turn *Turn) string {
	if !e.opts.Cfg.Duplex.QuoteInterruptionRecovery || turn == nil || turn.Transcript == "" || e.tools == nil || e.tools.quoteRevision != nil {
		return ""
	}
	if reply := quoteDirection(turn.Transcript); reply != "" && e.pendingQuoteID() != "" {
		return reply
	}
	return ""
}

type quoteScopeRequestState struct {
	revisedBreakdown bool
	announce         bool
	task             string
	priceOnly        bool
	priceFirst       bool // caller asked for the new total while inherited details were still pending
}

// This runs only on committed caller input. A speculative transcript must
// never change which parts of an eventual quote are spoken.
func (e *Engine) rememberQuoteScope(turn *Turn) {
	if !e.opts.Cfg.Duplex.QuoteInterruptionRecovery || e.tools == nil {
		return
	}
	priceOnly := quotePriceOnly.MatchString(turn.Transcript)
	if p := e.tools.quoteRevision; p != nil && priceOnly {
		p.ResumeBreakdown = false
	}
	id := e.pendingQuoteID()
	if id == "" {
		return
	}
	if e.tools.readoutScope.task == id && readyRequested(turn.Transcript) {
		e.tools.readoutScope.announce = true
	}
	// A separate product question ("交强险保什么？") is answered now. It
	// must not widen a previously narrowed callback to the entire plan.
	text := NormalizePhrase(turn.Transcript)
	if scope := &e.tools.readoutScope; scope.task == id && scope.revisedBreakdown {
		// An updated price is independently deliverable. A request for
		// it need not discard an interrupted explanation of the plan.
		if afterChangeTotal.MatchString(text) && e.pendingPlanTotal(text) == id {
			scope.priceFirst = true
		} else if quoteTotalDirection.MatchString(text) || quoteCoverageDirection.MatchString(text) ||
			quoteSequence.MatchString(text) {
			scope.priceFirst = false
		}
	}
	direction := quoteCoverageDirection.MatchString(text) || (quoteDirection(turn.Transcript) != "" && coverageRequest.MatchString(text))
	if priceOnly || direction || (coverageRequest.MatchString(text) && (strings.Contains(text, "方案") || strings.Contains(text, "保障范围"))) {
		scope := e.tools.readoutScope
		if scope.task != id {
			scope = quoteScopeRequestState{task: id}
		}
		scope.priceOnly = priceOnly
		e.tools.readoutScope = scope
	}
}
