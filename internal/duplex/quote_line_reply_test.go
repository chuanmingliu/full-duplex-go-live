package duplex

import (
	"strings"
	"testing"
)

func TestQuoteLineOnlyAgreesAcrossOptions(t *testing.T) {
	raw := `{"status":"quote","currency":"CNY","lines":[{"coverage":"测试险","choice":"6万","premium":31.2}],"variants":[{"lines":[{"coverage":"测试险","choice":"6万","premium":31.2}]}]}`
	for input, want := range map[string]string{
		"测试险呢？":     "测试险保额是6万，保费是31.2元。",
		"那测试险多少钱？":  "测试险这项是31.2元。",
		"测试险保额是多少？": "", "测试险多少钱，另一个呢？": "", "不要测试险呢？": "", "把测试险改成二十万呢？": "",
	} {
		if got := linePriceReply([]byte(raw), input); got != want {
			t.Errorf("%q => %q, want %q", input, got, want)
		}
	}
	for _, bad := range []string{strings.Replace(raw, "31.2", "13", 1), strings.Replace(raw, "31.2", "null", 1), strings.Replace(raw, "CNY", "USD", 1), strings.Replace(raw, `"variants"`, `"skipped":["测试险"],"variants"`, 1)} {
		if linePriceReply([]byte(bad), "测试险呢") != "" {
			t.Error("used an ambiguous quote")
		}
	}
}

func TestQuoteLineSplitAcknowledgement(t *testing.T) {
	e, task, _, turn := coalescedQuote(t)
	turn.Transcript = "好的。"
	if e.reusableQuoteID(turn) != task.ID || e.waitingQuoteID(turn) != "" {
		t.Fatal("split acknowledgement changed pending work")
	}
	turn.Transcript = "好的，改成两百万。"
	if e.reusableQuoteID(turn) != "" {
		t.Fatal("lost change request")
	}
	turn.Transcript = "好的。"
	task.Cancel()
	if e.reusableQuoteID(turn) != "" {
		t.Fatal("reused a cancelled quote")
	}
}
