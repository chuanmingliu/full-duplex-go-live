package duplex

import (
	"strings"
	"testing"
)

func TestDraftFuturePricingSpeech(t *testing.T) {
	const correction = "确认方案后就能重新核价。"
	for _, tc := range []struct{ input, want string }{
		{"其他保障不变，我就按这个给您算总价了。", "其他保障不变，" + correction},
		{"我给您重新算一下总价。", correction},
		{"我给您重新算一下总价。我先按这个给您算总价。", correction},
		{"我给您重新算一下总价？", "我给您重新算一下总价？"},
		{"我确认之后再给您算总价。", "我确认之后再给您算总价。"},
		{"我先解释一下保额。", "我先解释一下保额。"},
		{"我没给您重新算总价。", "我没给您重新算总价。"},
	} {
		for _, split := range []bool{false, true} {
			g := &quoteSpeechGuard{awaitingChoice: true, facts: &quoteSpeechFacts{}}
			var out strings.Builder
			if split {
				for _, r := range tc.input {
					out.WriteString(g.push(string(r), false))
				}
				out.WriteString(g.push("", true))
			} else {
				out.WriteString(g.push(tc.input, true))
			}
			if got := out.String(); got != tc.want {
				t.Errorf("split %v input %q got %q want %q", split, tc.input, got, tc.want)
			}
			active := &quoteSpeechGuard{wait: &quoteSpeechWait{id: "running"}}
			if got := active.push(tc.input, true); got != tc.input {
				t.Errorf("active task mutated %q to %q", tc.input, got)
			}
		}
	}
}

func TestDraftDoesNotHoldOtherSubjects(t *testing.T) {
	g := &quoteSpeechGuard{awaitingChoice: true, facts: &quoteSpeechFacts{}}
	if g.push("我", false) != "" || g.push("们可以", false) != "我们可以" {
		t.Fatal("delayed independent clause")
	}
}
