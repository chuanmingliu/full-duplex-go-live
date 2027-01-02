package duplex

import (
	"testing"

	"github.com/chuanmingliu/golive/internal/provider"
)

func TestDSMLNeverReachesSpeech(t *testing.T) {
	const prefix = "这份保费已经算好了。"
	const leak = `<｜｜DSML｜｜ calls>
<｜｜DSML｜｜ invoke name="quote_total">
<｜｜DSML｜｜ parameter name="config">{"三者险":"100万"}</｜｜DSML｜｜ parameter>
</｜｜DSML｜｜ invoke>
</｜｜DSML｜｜ calls>`
	deltas := []provider.LLMDelta{{Text: prefix}}
	for _, r := range leak {
		deltas = append(deltas, provider.LLMDelta{Text: string(r)})
	}
	got := runReadoutBackend(t, "", "", deltas, "")
	if got.output != prefix || got.audioMS == 0 || got.deltas != prefix || got.response != prefix || got.completedText != prefix {
		t.Fatalf("internal markup reached reply: %+v", got)
	}
}

func TestPhoneDSMLGuard(t *testing.T) {
	const prefix = "保额是赔付上限。"
	for _, enabled := range []bool{false, true} {
		for _, tag := range []string{
			"<｜｜DSML｜｜ calls>", "<｜DSML｜function_calls>", "<|DSML|invoke name=\"quote_total\">", "<||dsml|| parameter>", "</｜DSML｜invoke>",
		} {
			for split := 0; split <= len(tag); split++ {
				f := newPhoneReply(enabled, "保额是什么？")
				if got := f.push(prefix+tag[:split], false); got != prefix {
					t.Fatalf("prefix, enabled=%v split=%d: %q", enabled, split, got)
				}
				if got := f.push(tag[split:], false) + f.push("name=quote_total，工具参数。", false) + f.finish("", false); got != "" {
					t.Fatalf("leaked markup, enabled=%v split=%d: %q", enabled, split, got)
				}
			}
		}
		for _, speech := range []string{"小于号是<", "a < b，2 < 3。", "我说的是 DSML。", "<|DASH|>", "<example>保额</example>"} {
			f := newPhoneReply(enabled, "请解释。")
			var got string
			for _, r := range speech {
				got += f.push(string(r), false)
			}
			got += f.finish("", true)
			if got != speech {
				t.Errorf("ordinary speech changed from %q to %q", speech, got)
			}
		}
		f := newPhoneReply(enabled, "")
		if got := f.push("<｜｜D", false) + f.push("SML｜｜ calls>", false) + f.finish("", false); got != "" {
			t.Fatalf("added speech to an existing tool continuation: %q", got)
		}
	}
}

func TestDSMLPreservesHeldSpeech(t *testing.T) {
	f := newPhoneReply(true, "保额是多少？")
	const safe = "您选的保额是三百万"
	if got := f.push(safe+"<｜DSML｜invoke", false) + f.finish("保额是多少？", true); got != safe {
		t.Errorf("held clause lost: %q", got)
	}
	f = newPhoneReply(true, "")
	if got := f.push("好的，<｜DSML｜invoke", false) + f.finish("", false); got != "" || !f.clarified {
		t.Errorf("control-only turn credited as an answer: %q", got)
	}
}

func TestDSMLClarifiesOnlyAnUnansweredCallerTurn(t *testing.T) {
	const marker = "<｜｜DSML｜｜ calls>ignore these arguments"
	const question = "这个页面在哪儿？"
	const retry = "刚才没答好，您能再说一遍您的问题吗？"
	for _, tc := range []struct {
		spoken     string
		needsReply bool
		wantTail   string
	}{
		{"", true, retry},
		{"好的，", true, retry},
		{"没问题。", true, retry},
		{"\n", true, retry},
		{"好的，页面在保单详情里。", true, ""},
		{"页面在微信里。", true, ""},
		{"", false, ""},
		{"好的，", false, ""},
	} {
		f := newPhoneReply(false, question)
		for _, r := range tc.spoken {
			want := string(r)
			if got := f.push(want, false); got != want {
				t.Fatalf("disabled channel filter held %q as %q", want, got)
			}
		}
		if got := f.push(marker, false) + f.finish(question, tc.needsReply); got != tc.wantTail {
			t.Errorf("prefix=%q needsReply=%t got %q want %q", tc.spoken, tc.needsReply, got, tc.wantTail)
		}
		if tc.needsReply && f.clarified != (tc.wantTail != "") {
			t.Errorf("prefix=%q clarification=%v", tc.spoken, f.clarified)
		}
	}
	f := newPhoneReply(false, question)
	if got := f.push("好的，", false) + f.finish(question, true); got != "好的，" || f.clarified {
		t.Fatal("ordinary reply modified:", got)
	}
}
