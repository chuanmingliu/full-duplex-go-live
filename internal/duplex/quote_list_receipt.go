package duplex

import (
	"regexp"
	"strings"
)

// Only reduce an explicit list of selections. A mention of a product or
// its premium does not complete an explanation of what that product covers.
var (
	uncertainList = regexp.MustCompile(`不含|不包括|不包含|不保|没有(?:保|买|选|含|投)|没选|没买|未投保|取消|去掉|如果|假如|不是|改成|改为|调整|不选|不买|[？?]`)
	listIntro     = regexp.MustCompile(`^(?:这次|这份|本次|这个)?(?:的)?(?:方案)?(?:是|包括|包含|有)?`)
	listSelection = regexp.MustCompile(`^[\p{Han}]{1,16}险[零一二三四五六七八九十百千万两点0-9.]+(?:元)?$`)
	listedExtras  = regexp.MustCompile(`^([\p{Han}]{1,12}(?:险|税)(?:和[\p{Han}]{1,12}(?:险|税))*)(?:也)?(?:都)?包含在内$`)
	listedCharge  = regexp.MustCompile(`^(?:保费)?(?:是|为)?[零一二三四五六七八九十百千万两点0-9.]+元`)
)

func remainingList(original, spoken string) (string, bool) {
	if !strings.Contains(original, "、") || !strings.Contains(spoken, "险") || uncertainList.MatchString(original) || uncertainList.MatchString(spoken) {
		return "", false
	}
	body := listIntro.ReplaceAllString(strings.TrimRight(original, "。；;"), "")
	items, extra, _ := strings.Cut(body, "，")
	var missing []string
	heard := false
	for _, item := range strings.Split(items, "、") {
		if !listSelection.MatchString(item) {
			return "", false
		}
		if strings.Contains(spoken, item) {
			heard = true
		} else {
			missing = append(missing, item)
		}
	}
	if extra != "" {
		match := listedExtras.FindStringSubmatch(extra)
		if match == nil {
			return "", false
		}
		for _, name := range strings.Split(match[1], "和") {
			_, rest, found := strings.Cut(spoken, name)
			if found && listedCharge.MatchString(rest) {
				heard = true
			} else {
				missing = append(missing, name)
			}
		}
	}
	if !heard || len(missing) == 0 {
		return "", heard
	}
	return "这份方案包括" + strings.Join(missing, "、") + "。", true
}
