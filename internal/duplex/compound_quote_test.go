package duplex

import (
	"strings"
	"testing"

	"github.com/chuanmingliu/golive/internal/provider"
)

func TestConfirmedPriceWithQuestion(t *testing.T) {
	for _, tc := range []struct {
		text, tier string
		def        bool
	}{
		{"帮我按，三者三百万，算一下保费，刚才你说的保额是什么意思？", "300万", true},
		{"按三者三百万报价，另外改成两百万，保额是什么意思？", "", false},
		{"按三者三百万报价，为什么不算两百万？", "", false},
		{"按三者三百万报价，顺便问下免赔额是什么意思？", "300万", true},
		{"按三者险两百万报价。", "200万", false},
		{"不要按三者三百万报价。", "", false},
		{"按三者三百万报价，等等先别算。", "", false},
		{"三者险最高保三百万吗？", "", false},
	} {
		v, q := quoteAndQuestion(tc.text)
		if v != tc.tier || q != tc.def {
			t.Fatalf("%q = %q, %v", tc.text, v, q)
		}
	}
}

func TestComparisonNoteOnlyOnCurrentQuestion(t *testing.T) {
	history := []provider.Message{{Role: provider.RoleUser, Content: "我没空看微信。"}, {Role: provider.RoleUser, Content: "那两档差多少钱？"}}
	if note := quoteReplyNote(history); !strings.Contains(note, "待比较范围") || !strings.Contains(note, "已选择电话") {
		t.Fatal(note)
	}
	history = append(history, provider.Message{Role: provider.RoleAssistant, Content: "确认比较吗？"}, provider.Message{Role: provider.RoleUser, Content: "保额是什么意思？"})
	if note := quoteReplyNote(history); strings.Contains(note, "待比较范围") || !strings.Contains(note, "已选择电话") {
		t.Fatal(note)
	}
}
