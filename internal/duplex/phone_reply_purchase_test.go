package duplex

import (
	"strings"
	"testing"

	"github.com/chuanmingliu/golive/internal/provider"
)

// Match what the speech pipeline receives, including callbacks that split
// numbers or action words across token deltas.
func TestPhonePurchaseInstructions(t *testing.T) {
	const steps = "您可以点开报价链接，核对保额和保费，再确认投保。"
	const online = "您可以在投保页面确认。"
	const app = "您可以在微信里的报价小程序查看方案，再确认投保。"
	const quote = "这套方案还没提交计算。"
	for _, tc := range []struct{ input, reply, want string }{
		{"那后面怎么购买？", steps, steps},
		{"我说怎么购买。", app, app},
		{"我问的是这份车险怎么买呀？", online, online},
		{"那在哪里能投保？", online, online},
		{"怎么在微信上购买？", app + "我马上把链接发给您。", app},
		{"我不是问怎么购买，我问的是保费。", quote + steps, quote},
		{"怎么付款？", "好的。" + steps, "好的。" + steps},
		{"按这个方案，如何下单呢？", steps, steps},
		{"我要在哪儿付款？", steps, steps},
		{"怎么买？", online + "您再加一下我的微信。", online},
		{"购买流程是什么？", online, online},
		{"怎么购买？", online + "我给您发个链接。", online},
		{"先别发链接，告诉我怎么购买。", "先核对险种。" + steps, "先核对险种。"},
		{"保额是什么意思？", "保额是约定的保障额度。" + steps, "保额是约定的保障额度。"},
		{"怎么买更划算？", "主要看您的保障需求。" + steps, "主要看您的保障需求。"},
		{"已经购买了，怎么报案？", "请先联系保险公司。" + steps, "请先联系保险公司。"},
		{"我不想购买了。", "好的。" + steps, "好的。"},
		{"不用你先那么算的。", quote + "您要是想先看看报价，可以点开链接。", quote},
		{"我先不看了。", quote + "如果您还有需要，那您可以打开小程序。", quote},
		{"不用你先那么算的。", quote + "您要是想先看看报价，可以先核对保障。", quote + "您要是想先看看报价，可以先核对保障。"},
	} {
		for _, parts := range [][]string{{tc.reply}, strings.Split(tc.reply, "")} {
			f := newPhoneReply(blockChannelPitch(tc.input), tc.input)
			var got string
			for _, p := range parts {
				got += f.push(p, false)
			}
			got += f.finish(tc.input, true)
			if got != tc.want {
				t.Errorf("%q: got %q want %q", tc.input, got, tc.want)
				break
			}
		}
	}
}

func TestPhoneBlockedCheckoutRetainsQuestion(t *testing.T) {
	const correction = "我说怎么购买。"
	var history []provider.Message
	seen := map[string]bool{}
	for _, answer := range []string{"我给您发个链接。", "您再加一下我的微信。", "您还有哪儿想了解的？", "我给您发个链接。"} {
		f := newPhoneReply(blockChannelPitch(correction), correction)
		f.readHistory(history)
		got := ""
		for _, r := range answer {
			got += f.push(string(r), false)
		}
		got += f.finish(correction, true)
		if got == "" || strings.Contains(got, "还有哪儿") || strings.Contains(got, "发") || strings.Contains(got, "微信") {
			t.Errorf("blocked %q yielded %q", answer, got)
		}
		if seen[got] {
			t.Errorf("cycled back to an earlier reply %q", got)
		}
		seen[got] = true
		if f.clarified != strings.Contains(got, "？") {
			t.Errorf("clarification status lost for %q", got)
		}
		history = append(history, provider.Message{Role: provider.RoleUser, Content: correction}, provider.Message{Role: provider.RoleAssistant, Content: got})
	}
}

func TestPhoneBlockedQuestionHistory(t *testing.T) {
	const question = "那电子发票能开吗？"
	const pitch = "您微信里查看。"
	f := newPhoneReply(true, question)
	first := f.push(pitch, false) + f.finish(question, true)
	g := newPhoneReply(true, question)
	g.readHistory([]provider.Message{{Role: provider.RoleAssistant, Content: first}, {Role: provider.RoleUser, Content: question}})
	second := g.push(pitch, false) + g.finish(question, true)
	if first == second || !g.clarified || !strings.Contains(second, "开具") {
		t.Fatalf("repeat clarification %q followed by %q", first, second)
	}
	f = newPhoneReply(true, "怎么购买？")
	f.readHistory([]provider.Message{{Role: provider.RoleUser, Content: "我不想加微信。"}})
	got := f.push("您可以在微信里购买。", false) + f.finish("怎么购买？", true)
	if strings.Contains(got, "微信") || !strings.Contains(got, "投保") {
		t.Fatalf("did not respect earlier refusal: %q", got)
	}
	for _, q := range []string{question, "我说怎么购买。"} {
		f = newPhoneReply(true, q)
		if got := f.push("我给您发个链接。", false) + f.finish(q, false); got != "" {
			t.Fatalf("unexpected reply during existing tool operation %q", got)
		}
	}
}

func TestPhonePurchasePrompt(t *testing.T) {
	for _, tc := range []struct {
		question string
		want     bool
	}{
		{"那后面怎么购买？", true},
		{"我说怎么购买。", true},
		{"在哪里能付款？", true},
		{"怎么买才划算？", false},
		{"我不买。", false},
		{"三者险可以赔什么？", false},
	} {
		msgs := []provider.Message{{Role: provider.RoleUser, Content: "怎么下单？"}, {Role: provider.RoleAssistant, Content: "您可以核对方案。"}, {Role: provider.RoleUser, Content: tc.question}}
		note := quoteReplyNote(msgs)
		if strings.Contains(note, "不引导操作") == tc.want || (tc.want && !strings.Contains(note, "不承诺")) {
			t.Errorf("%s: %q", tc.question, note)
		}
	}
}

func TestPhoneIncompleteConditionalAndContactPitch(t *testing.T) {
	for _, tc := range []struct {
		input, reply, want string
		needs              bool
	}{
		{"先不调整。", "先核对信息。您要是先看看报价，", "先核对信息。", true},
		{"先不调整。", "好的。您要是先看看报价，", "", false},
		{"明白了。", "好的。好的。", "好的。", true},
		{"我说怎么买？", "请在微信加我，我把报价单发给您。", "", false},
		{"怎么购买？", "加一下我，给您安排。", "", false},
		{"怎么买？", "如果信息都正确，提交后按提示支付。", "如果信息都正确，提交后按提示支付。", true},
	} {
		f := newPhoneReply(true, tc.input)
		var got string
		for _, r := range tc.reply {
			got += f.push(string(r), false)
		}
		got += f.finish(tc.input, tc.needs)
		if got != tc.want {
			t.Errorf("%s: got %q want %q", tc.reply, got, tc.want)
		}
	}
}

func TestCheckoutRepairResetsWithNewTopic(t *testing.T) {
	f := newPhoneReply(true, "如何购买？")
	f.readHistory([]provider.Message{
		{Role: provider.RoleUser, Content: "怎么买？"},
		{Role: provider.RoleAssistant, Content: checkoutSteps},
		{Role: provider.RoleUser, Content: "换一个方案，不用微信。"},
		{Role: provider.RoleAssistant, Content: "好。"},
		{Role: provider.RoleUser, Content: "如何购买？"},
	})
	if f.checkout || f.fallback("如何购买？") != checkoutSteps {
		t.Fatal("new question inherited prior steps or forgot refusal")
	}
}

func TestCheckoutNeverLeavesOnlyChannelNavigation(t *testing.T) {
	const question = "我说怎么，购买。"
	const help = "您先打开微信，进入报价小程序核对投保信息，再按提示付款。"
	for _, tc := range []struct{ reply, want string }{
		{"您先打开微信，", checkoutSteps},
		{"好嘞，您点开车险管家发的报价链接。", checkoutSteps},
		{"没问题，我直接把链接发给您。", checkoutSteps},
		{"您在微信里打开车险管家发的产品报价链接，进去后按页面提示核对保障和保费，再提交就行。", checkoutSteps},
		{"您先在微信里点开车险管家发的那份报价链接，核对后付款。", checkoutSteps},
		{"您已经收到报价链接了，点开支付。", checkoutSteps},
		{"如果您收到了报价链接，可以先核对险种再提交投保。", "如果您收到了报价链接，可以先核对险种再提交投保。"},
		{"您先打开微信，我把链接发给您。", checkoutSteps},
		{"您在微信里打开车险管家发您的报价小程序，核对保费。", checkoutSteps},
		{"请先进入小程序。", checkoutSteps},
		{"先点开报价链接", checkoutSteps},
		{"您先打开微信。进入小程序核对保费后提交投保。", "您先打开微信。进入小程序核对保费后提交投保。"},
		{help, help},
	} {
		f := newPhoneReply(blockChannelPitch(question), question)
		var got string
		for _, r := range tc.reply {
			got += f.push(string(r), false)
		}
		got += f.finish(question, true)
		if got != tc.want {
			t.Errorf("input %q: got %q want %q", tc.reply, got, tc.want)
		}
	}
}

func TestStandaloneProcedureOnly(t *testing.T) {
	for _, input := range []string{"那后面，怎么购买？", "我说怎么，购买。", "这份车险如何投保？", "请问怎么买？"} {
		f := newPhoneReply(true, input)
		if f.procedureReply(input) != checkoutSteps {
			t.Errorf("missed %q", input)
		}
		f.checkoutUsed[0] = true
		if f.procedureReply(input) != checkoutHelp[1] {
			t.Errorf("repeated %q", input)
		}
		f.checkoutUsed[1] = true
		if f.procedureReply(input) != "" {
			t.Errorf("looped %q", input)
		}
	}
	for _, input := range []string{"先报个价，怎么买？", "我问的是微信里怎么购买？", "免赔额是什么意思，怎么购买？", "不想买。", "如何付款？", "我不是问怎么购买。"} {
		f := newPhoneReply(true, input)
		if f.procedureReply(input) != "" {
			t.Errorf("replaced %q", input)
		}
	}
}
