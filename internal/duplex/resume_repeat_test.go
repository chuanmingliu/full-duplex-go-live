package duplex

import (
	"strings"
	"testing"

	"github.com/chuanmingliu/golive/internal/provider"
)

func TestResumedAnswerDropsOnlyTheCompleteRepeatedClause(t *testing.T) {
	const answer = "倒车蹭柱子这种修自己车的情况，就是车损险赔的"
	const rest = "三者险是赔别人的，自己车的损失它不管。"
	for _, tc := range []struct{ previous, next, want string }{
		{answer + "。", answer + "；" + rest, rest},
		{answer + "。", answer + "。" + rest, rest},
		{answer + "。", answer + "吗？", answer + "吗？"},
		{answer + "。", answer, answer},
		{answer + "。", rest, rest},
		{"总价是四千四百八十九元。", "总价是四千四百八十八元。", "总价是四千四百八十八元。"},
		{"可以。", "可以，继续。", "可以，继续。"},
	} {
		f := newResumeRepeatFilter([]provider.Message{{Role: provider.RoleAssistant, Content: tc.previous}})
		var heard strings.Builder
		for _, r := range tc.next {
			heard.WriteString(f.Push(string(r)))
		}
		heard.WriteString(f.Flush())
		if heard.String() != tc.want {
			t.Fatalf("heard %q want %q", heard.String(), tc.want)
		}
	}
}
