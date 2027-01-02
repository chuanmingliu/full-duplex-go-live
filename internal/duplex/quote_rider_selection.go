package duplex

import (
	"regexp"
	"strings"

	"github.com/chuanmingliu/golive/internal/live"
)

var medicalOptionsQuestion = regexp.MustCompile(`^(?:那|请问|我想问一下)?医保外用药(?:责任险)?(?:这块儿?)?(?:怎么选|如何选|有哪些(?:档位|选项|选择))呢?$`)
var medicalSelectionTail = regexp.MustCompile(`^(?:那|请问)?[您你]?(?:想|要|想要)?(?:(?:给|加|选)哪一?[类项种块]加?(?:选(?:哪个档位|哪一档))?|选(?:哪个档位|哪一档))(?:呢|啊)?[？?]$`)

// Called only for an exact, current stage receipt validated by stagedSplitReadback.
// The caller answered the invitation by selecting all three offered riders.
// Require completed playback of the options and a selection-only remainder.
// Neither a cut definition nor a different unanswered question is covered.
func coveredRiderSelection(offer *speechObligation, edit *live.InterruptionContext, rev *pendingQuoteRevision) bool {
	if offer.owner != nil || offer.interruptedBy != edit.ItemID || offer.interruptedByRevision != edit.Revision ||
		offer.compact || offer.remainder != "" || offer.comparison != [2]string{} ||
		len(rev.Config) != 3 || !sharedMedicalRequest.MatchString(NormalizePhrase(edit.Request)) {
		return false
	}
	cp := offer.checkpoint
	if !medicalOptionsQuestion.MatchString(NormalizePhrase(cp.Request)) {
		return false
	}
	for _, term := range []string{"三者", "司机", "乘客", "共享保额"} {
		if !strings.Contains(cp.Completed, term) {
			return false
		}
	}
	tail := strings.TrimSpace(cp.Segment + cp.Draft)
	tail = strings.NewReplacer("，", "", ",", "", " ", "").Replace(tail)
	return medicalSelectionTail.MatchString(tail)
}
