package duplex

import (
	"github.com/chuanmingliu/golive/internal/provider"
	"regexp"
	"strings"
)

const medicalScopeQuestion = "先登记明确的主险改动。医保外尚未选定，不计算、不猜档位。请问医保外要加三者、司机还是乘客，保额要哪一档？"

var combinedMainSelection = regexp.MustCompile(`三者(?:责任)?险?(?:保额)?(?:改成|调到|按|选)?([0-9一二两三四五六七八九十百]+万)[，,、和 ]*乘客(?:责任)?险?(?:每座)?(?:改成|调到|按|选)?([0-9一二两三四五六七八九十百]+万)[，,、 ]*(?:再)?加(?:上)?医保外(?:用药)?(?:责任险)?`)
var medicalChoice = regexp.MustCompile(`^(?:就|那|加|选|加上)?(三者|司机|乘客|司机乘客)(?:的)?(?:医保外(?:用药)?(?:责任险)?)?(?:每座|各|按|选|配个|加个|单独)?(共享保额|[0-9一二两三四五六七八九十百]+万)?(?:吧|就行)?$`)

var referredLiability = regexp.MustCompile(`三者险?[^。！？?!]{0,55}?(?:。[您你][^险医保责。！？?!]{0,24})?(?:提到|改成|调到)([0-9一二两三四五六七八九十百]+万)`)
var referredPassenger = regexp.MustCompile(`乘客(?:责任)?险(?:提到|调到|改成)(?:每座)?([0-9一二两三四五六七八九十百]+万)[，,、 ]*(?:再)?加(?:上)?医保外(?:用药)?(?:责任险)?(?:[，,。？！?!]|$)`)

// An explicit reference to the prior recommendation can span two replies.
// Extract only proposed changes, never ordinary readouts or conflicting tiers.
func (e *Engine) referredQuoteChanges() map[string]any {
	changes := map[string]any{}
	for i := len(e.history) - 1; i >= max(0, len(e.history)-12); i-- {
		m := e.history[i]
		if m.Role == provider.RoleUser && (strings.Contains(m.Content, "不改") || strings.Contains(m.Content, "不加") || strings.Contains(m.Content, "不要")) {
			break
		}
		if m.Role != provider.RoleAssistant {
			continue
		}
		if strings.Contains(m.Content, "合计") {
			break
		}
		for key, pattern := range map[string]*regexp.Regexp{"三者险": referredLiability, "乘客责任险": referredPassenger} {
			for _, match := range pattern.FindAllStringSubmatch(m.Content, -1) {
				val := normalizeRiderLimit(match[1])
				if prior, ok := changes[key]; ok && prior != val {
					return nil
				}
				changes[key] = val
			}
		}
	}
	if len(changes) != 2 {
		return nil
	}
	return changes
}
func (e *Engine) partialQuoteChanges(text string) map[string]any {
	if (strings.Contains(text, "按照刚才") || strings.Contains(text, "按刚才")) && (strings.Contains(text, "直接报") || strings.Contains(text, "报价")) && !strings.Contains(text, "不要") && !strings.Contains(text, "不用报") {
		return e.referredQuoteChanges()
	}
	accepted := false
	switch NormalizePhrase(text) {
	case "好", "好的", "是", "可以", "按这个来", "确认报价":
		accepted = true
	}
	if accepted {
		if e.tools.quoteRevision != nil {
			return nil
		}
		for i := len(e.history) - 1; i >= 0; i-- {
			m := e.history[i]
			if m.Role == provider.RoleUser && NormalizePhrase(m.Content) == NormalizePhrase(text) {
				continue
			}
			if m.Role == provider.RoleUser {
				return nil
			}
			if m.Role == provider.RoleAssistant && m.Content != "" {
				if !strings.ContainsAny(m.Content, "？?") || !strings.Contains(m.Content, "确认") && !strings.Contains(m.Content, "按这个") {
					return nil
				}
				text = m.Content
				break
			}
		}
	} else if strings.ContainsAny(text, "？?") || strings.Contains(text, "不要") || strings.Contains(text, "不加") || strings.Contains(text, "不按") || strings.Contains(text, "如果") || strings.Contains(text, "比较") || strings.Contains(text, "还是") {
		return nil
	}
	m := combinedMainSelection.FindStringSubmatch(text)
	if m == nil {
		return nil
	}
	// A specific medical choice belongs to normal selection handling.
	suffix := text[strings.Index(text, m[0])+len(m[0]):]
	if strings.Contains(suffix, "万") || strings.Contains(suffix, "共享") {
		return nil
	}
	return map[string]any{"三者险": spokenMedicalValue(m[1]), "乘客责任险": normalizeRiderLimit(m[2])}
}
func medicalScopeAnswer(text, previous string) (scope, limit string) {
	text = NormalizePhrase(text)
	if m := medicalChoice.FindStringSubmatch(text); m != nil {
		return m[1], normalizeRiderLimit(m[2])
	}
	if previous != "" {
		return previous, normalizeRiderLimit(text)
	}
	return "", ""
}
