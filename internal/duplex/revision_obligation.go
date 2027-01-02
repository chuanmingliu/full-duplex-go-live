package duplex

import (
	"regexp"
	"slices"
	"strings"
)

// The proposal's scope is the validated change, never the surrounding
// question. Two different questions can repeat the same proposal. Asking
// one is evidence of speech, never of the caller's consent to the other.
var readbackQuestion = regexp.MustCompile(`(?:您看|您)?(?:这样|这么|这份方案)?(?:对吗|可以吗|没问题吧|确认吗|行吗|是吗|还有(?:其他保障|别的|别的保障|其他)?(?:要|需要|想)?(?:改|调整)的?吗|其他保障还需要(?:调整|改)吗)$`)
var readbackUnchanged = regexp.MustCompile(`其他(?:保障)?(?:都|保持)?不变$`)
var readbackChoice = regexp.MustCompile(`^(?:嗯|好的|好|那|您|这个)*([\p{Han}]+?)(?:的?保额)?(?:按|调到|调成|改到|改成|换成|改为|是|就按|定为|保|选)([0-9一二两三四五六七八九十百千]+万|共享保额)$`)

func readbackBody(text string) (string, bool) {
	body := NormalizePhrase(text)
	edit := readbackQuestion.ReplaceAllString(body, "")
	return readbackUnchanged.ReplaceAllString(edit, ""), edit != body
}

func readbackMatches(body string, changes map[string]any) bool {
	if len(changes) != 1 {
		return false
	}
	m := readbackChoice.FindStringSubmatch(body)
	if m == nil {
		return false
	}
	name, choice := m[1], m[2]
	if name == "三者" || name == "第三者责任险" {
		name = "三者险"
	}
	if strings.HasSuffix(choice, "万") {
		choice = canonicalLiabilityAmount(choice)
	}
	return changes[name] == choice
}

// Receipt comes only from a naturally completed foreground response.
// Never infer an edit from a shorthand question: compare the interrupted
// proposal and the new readback to the same already-staged revision.
func (e *Engine) settleSpokenConfirmation(t *Turn, spoken string) {
	if e.tools == nil || e.tools.quoteRevision == nil || !e.obligations.pending() {
		return
	}
	rev := e.tools.quoteRevision
	if rev.ID == "" || rev.NeedsMedical || len(e.tools.unresolvedQuoteRequests) != 0 {
		return
	}
	changes := rev.Config
	if len(changes) == 0 && len(rev.Configs) == 1 {
		changes = rev.Configs[0]
	} else if len(rev.Configs) != 0 {
		return
	}
	body, asked := readbackBody(spoken)
	if !asked || !readbackMatches(body, changes) {
		return
	}
	memory, _ := e.memorySnapshot()
	if !e.quoteRevisionCurrent(rev, memory) {
		return
	}
	e.obligations.stack = slices.DeleteFunc(e.obligations.stack, func(o *speechObligation) bool {
		if o.quoteRevisionID != rev.ID || o.owner != nil || o.compact || o.remainder != "" || o.comparison != [2]string{} {
			return false
		}
		cp := o.checkpoint
		if unansweredInstruction(cp.Request) || strings.Contains(cp.Segment+cp.Draft, "…") {
			return false
		}
		if cut := t.interruption; cut != nil && cut.ItemID == cp.ItemID && cut.Revision != cp.Revision {
			return false
		}
		offer, _ := readbackBody(cp.Completed + cp.Segment + cp.Draft)
		if !readbackMatches(offer, changes) {
			return false
		}
		e.log.Info("turn: confirmation already played", "turn", t.ID, "source", cp.ItemID, "revision", rev.ID)
		return true
	})
}

// A selection invitation is obsolete once the caller has supplied the
// choices and the server has staged those choices. Check the completed
// options, not just a topic keyword in the interrupted draft.
var offeredTopic = regexp.MustCompile(`^(?:那|请问|我想问一下|你这个|这个)*([\p{Han}]+?)(?:这块儿?)?(?:怎么选|如何选|有哪些(?:档位|选项|选择)|还能调吗|能调吗|可以调吗)呢?$`)
var selectionInvitation = regexp.MustCompile(`^(?:(?:费用|保费|价格)(?:得|要|需要)?看(?:实际|具体)?报价(?:明细)?)?(?:那|请问|您看)*(?:您|你)?(?:想要|想|要|准备|打算)?(?:(?:给|加|选)?哪一?[类项种块]加?(?:加多少|选哪个档位|选哪一档)?|(?:选|加)(?:哪个档位|哪一档)|(?:调到|调整到|改成|加|选)多少)(?:呢|啊)?$`)

func offerAnswered(o *speechObligation, rev *pendingQuoteRevision) bool {
	if o.owner != nil || o.compact || o.remainder != "" || o.comparison != [2]string{} {
		return false
	}
	cp := o.checkpoint
	topic := offeredTopic.FindStringSubmatch(NormalizePhrase(cp.Request))
	if topic == nil || cp.Completed == "" || !selectionInvitation.MatchString(NormalizePhrase(cp.Segment+cp.Draft)) {
		return false
	}
	// Preserve punctuation when matching numbers. "10万" is not a
	// distinct option in "110万", and adjacent tiers can touch after
	// punctuation is stripped.
	limits := liabilityAmount.FindAllString(cp.Completed, -1)
	for i, limit := range limits {
		limits[i] = canonicalLiabilityAmount(limit)
	}
	for key, v := range rev.Config {
		coverage, role, _ := strings.Cut(key, "-")
		choice, ok := v.(string)
		if !ok || choice == "" || !strings.Contains(cp.Completed, role) {
			return false
		}
		if strings.HasSuffix(choice, "万") {
			if !slices.Contains(limits, choice) {
				return false
			}
		} else if !strings.Contains(cp.Completed, choice) {
			return false
		}
		if coverage != topic[1] && strings.TrimSuffix(coverage, "责任险") != topic[1] {
			return false
		}
	}
	return len(rev.Config) > 0
}

func (e *Engine) retireStagedOffer(p *pendingResponse) {
	stack := e.obligations.stack
	if len(stack) == 0 || !p.server || p.turn == nil || !p.turn.Committed() || !e.tracker.IsCurrent(p.turn) ||
		!e.confirmsQuoteRevisions() || len(p.calls) != 1 || p.calls[0].Name != "quote_total" {
		return
	}
	t, rev := p.turn, e.tools.quoteRevision
	if rev == nil || rev.TurnID != t.ID || rev.NeedsMedical || len(rev.Config) == 0 || len(rev.Configs) != 0 ||
		len(e.tools.unresolvedQuoteRequests) > 0 || p.outputs[p.calls[0].ID] != revisionReply("awaiting_confirmation", quoteRevisionSaved, rev) {
		return
	}
	memory, _ := e.memorySnapshot()
	if !e.quoteRevisionCurrent(rev, memory) {
		return
	}
	i := len(stack) - 1
	id, version := t.ID, t.Revision
	// A reprice suffix may interrupt the choice itself. Retain the existing
	// split-edit checks and never skip over an unrelated intervening turn.
	if cp := t.interruption; i > 0 && cp != nil && stack[i].owner == nil && stack[i].checkpoint == *cp && e.stagedSplitReadback(t, rev) != "" {
		id, version = cp.ItemID, cp.Revision
		i--
	}
	offer := stack[i]
	if offer.interruptedBy != id || offer.interruptedByRevision != version || !offerAnswered(offer, rev) {
		return
	}
	e.obligations.stack = slices.Delete(stack, i, i+1)
	e.log.Info("turn: selection question answered by staged edit", "source", offer.checkpoint.ItemID, "turn", t.ID, "revision", rev.ID)
}
