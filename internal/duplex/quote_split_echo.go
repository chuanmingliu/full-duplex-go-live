package duplex

import (
	"regexp"
	"strings"
)

var splitAdjustmentQuestion = regexp.MustCompile(`(?:您看)?(?:还有(?:其他|别的)(?:保障)?(?:要|需要)调整的?吗|其他保障还需要改吗)[？?]$`)

var sharedRiderGroup = regexp.MustCompile(`^(?:三者|司机|乘客)(?:和?(?:三者|司机|乘客)){0,2}的?医保外用药(?:责任险)?(?:也都|也|都)?(?:按|选|用)共享保额(?:加上)?`)

// Speech may put the coverage before the count or read the selected
// riders in separate clauses. This checks an echo of a validated stage
// only. Never use assistant speech to expand a caller's requested scope.
func sharedRiderEcho(body string) bool {
	body = strings.TrimSuffix(body, "给您重新算一下")
	if sharedMedicalRequest.MatchString(strings.TrimPrefix(body, "医保外用药")) {
		return true
	}
	for _, scope := range []string{"三者", "司机", "乘客"} {
		if strings.Count(body, scope) != 1 {
			return false
		}
	}
	for body != "" {
		group := sharedRiderGroup.FindString(body)
		if group == "" {
			return false
		}
		body = body[len(group):]
	}
	return true
}
