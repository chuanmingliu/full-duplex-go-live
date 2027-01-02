package duplex

import (
	"regexp"
	"slices"
	"strings"

	"github.com/chuanmingliu/golive/internal/provider"
)

// Require both an explicit refusal to add and a statement of curiosity.
// A bare refusal can instead be a correction to an earlier change.
const declineAddition = `我?(?:这项|这个)?(?:暂时|先|暂时先)?(?:不加|不用加)(?:了|吧)?`
const informationOnly = `我?(?:就|只)是?想?(?:问问|问一下|了解一下)(?:而已)?`

var declinedRiderInquiry = regexp.MustCompile(`^(?:嗯|好|那)?(?:` + declineAddition + informationOnly + `|` + informationOnly + declineAddition + `)$`)

// Only standalone questions about the current offer are eligible. Leave
// edits, interruptions and callbacks to their respective owners.
func (e *Engine) riderInfoReply(turn *Turn) string {
	if turn.Scripted || turn.QuoteResult || turn.Readout != "" || turn.Opening != "" || turn.questionPrefix != "" ||
		turn.resumePoint != nil || turn.combined != nil || turn.separateRecovery || turn.waitingAnswerFor != nil || turn.waitingTask != "" ||
		e.pendingInterruption != nil || e.obligations.pending() || e.waitingAnswer != nil || len(e.tools.unresolvedQuoteRequests) != 0 {
		return ""
	}

	ts := e.tools
	d := ts.quoteDelivery
	complete := ts.lastResultComplete && !ts.lastResultCut && (d == nil || d.status == "complete")
	text := NormalizePhrase(turn.Transcript)
	if complete {
		if reply := e.planListingReply(text); reply != "" {
			return reply
		}
	}
	if medicalOptionsQuestion.MatchString(text) {
		if !complete {
			// An unfinished comparison can stay parked while we explain
			// available options. Do not mark any tier heard or select it.
			task, queued := e.speechQuote()
			if queued || task == nil || d == nil || !d.preparedComparison || d.task != task ||
				d.status != "interrupted" || task.ID == "" || task.ID != ts.quoteTaskID ||
				ts.confirmedRevision == "" || d.interruptions == 0 || d.total.pending {
				return ""
			}
		}
		// The catalog, not the selected tier or a prior model response,
		// determines whether every rider offers both types of limit.
		options := e.quoteSchema().Options
		for _, name := range []string{thirdPartyMedical, driverMedical, passengerMedical} {
			choices := options[name]
			if !slices.Contains(choices, "共享保额") || !slices.ContainsFunc(choices, amountChoice.MatchString) {
				return ""
			}
		}
		return "医保外用药分三者、司机和乘客三项。每项都能跟主险共享保额，也能单独选额度。"
	}
	if !complete || strings.ContainsAny(turn.Transcript, "？?") || !declinedRiderInquiry.MatchString(text) {
		return ""
	}
	// History may already contain the current caller turn. Only the
	// immediately preceding answer can establish the subject of "add".
	i := len(e.history) - 1
	if i >= 0 && e.history[i].Role == provider.RoleUser && e.history[i].Content == turn.Transcript {
		i--
	}
	if i < 0 || e.history[i].Role != provider.RoleAssistant {
		return ""
	}
	answer := e.history[i].Content
	if strings.Contains(answer, "附加险") && !strings.Contains(answer, "微信") {
		turn.ackOnly = true
		return "好，先不加。"
	}
	return ""
}
