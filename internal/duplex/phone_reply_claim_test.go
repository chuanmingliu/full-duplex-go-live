package duplex

import (
	"strings"
	"testing"

	"github.com/chuanmingliu/golive/internal/provider"
)

func TestPhoneClaimReporting(t *testing.T) {
	const ask = "车被剐蹭了，怎么报案？"
	const app = "您可以在承保公司的官方APP里选择理赔报案，按提示填写事故信息。"
	const step = "请先联系承保公司的客服报案。"
	for _, tc := range []struct{ input, reply, want string }{
		{ask, "嗯，车被剐蹭了，您可以点开微信里的链接。", claimContact},
		{ask, "嗯，车被剐蹭了，" + app, app},
		{ask, "您的车被剐蹭了的话，我给您发个报案链接。", claimContact},
		{ask, "车被剐蹭了", claimContact},
		{ask, "好的。", claimContact},
		{ask, "请在微信加我。", claimContact},
		{ask, "报价小程序可以直接购买。", claimContact},
		{ask, step + "我给您发送短信。", step},
		{"在APP里怎么报案？", app + "您再加我一下。", app},
		{"报案流程是什么？", step + "您还可以在APP里看报价。", step},
		{"电话里讲，怎么报案？", app, claimContact},
		{"我不是问怎么报案，我是问保费。", "保费是保险的费用。" + app, "保费是保险的费用。"},
		{"报案会影响保费吗？", "要看具体情况。" + app, "要看具体情况。"},
	} {
		for _, parts := range [][]string{{tc.reply}, strings.Split(tc.reply, "")} {
			f := newPhoneReply(blockChannelPitch(tc.input), tc.input)
			got := ""
			for _, part := range parts {
				got += f.push(part, false)
			}
			got += f.finish(tc.input, true)
			if got != tc.want {
				t.Errorf("%s: %q yielded %q, want %q", tc.input, tc.reply, got, tc.want)
			}
		}
	}
}

func TestPhoneClaimNoOrphanDuringToolCall(t *testing.T) {
	const ask = "车被剐蹭了，怎么报案？"
	f := newPhoneReply(blockChannelPitch(ask), ask)
	if got := f.push("嗯，车被剐蹭了，", false); got != "" {
		t.Fatal("emitted echo", got)
	}
	if got := f.finish(ask, false); got != "" {
		t.Fatal("extra speech during tool use", got)
	}
}

func TestPhoneClaimRepeatAndStream(t *testing.T) {
	const ask = "怎么报案？"
	f := newPhoneReply(blockChannelPitch(ask), ask)
	f.readHistory([]provider.Message{{Role: provider.RoleAssistant, Content: claimContact}, {Role: provider.RoleUser, Content: ask}})
	if got := f.push("这种情况啊，我给您发链接。", false) + f.finish(ask, true); !f.clarified || !strings.Contains(got, "报案入口") || strings.Contains(got, "链接") {
		t.Fatal("repeated or leaked a pitch", got)
	}
	f = newPhoneReply(blockChannelPitch(ask), ask)
	const first = "可以先联系保险公司，"
	if got := f.push(first, false); got != first {
		t.Fatalf("first safe step delayed: %q", got)
	}
	if got := f.push("您加一下我的微信。", false) + f.finish(ask, true); got != "" {
		t.Fatalf("appended pitch: %q", got)
	}
}

func TestReportingStepsRequireWholeQuestion(t *testing.T) {
	for _, q := range []string{"请问，出险后怎么报案？", "异地出险报案，怎么弄？", "发生事故后如何办理报案？", "报案流程是什么？"} {
		f := newPhoneReply(true, q)
		if f.reportingSteps(q) != claimContact {
			t.Errorf("missing procedure for %s", q)
		}
		f.previous = NormalizePhrase(claimContact)
		if f.reportingSteps(q) != "" {
			t.Fatal("repeated reporting instructions")
		}
	}
	for _, q := range []string{"我不想报案。", "异地出险报案。", "怎么报案，还用拍照吗？", "已经报案了，怎么弄？", "有人受伤了，怎么报案？", "请帮我报案", "在APP里怎么报案？", "报案后能赔多少？"} {
		f := newPhoneReply(true, q)
		if f.reportingSteps(q) != "" {
			t.Errorf("overrode a different request: %s", q)
		}
	}
}
