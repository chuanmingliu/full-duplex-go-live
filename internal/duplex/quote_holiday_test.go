package duplex

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/chuanmingliu/golive/internal/tools"
)

func TestHolidayDraftIgnoresPricingOnCoverageQuestions(t *testing.T) {
	e := confirmationEngine()
	e.tools.quoteBrief = &tools.QuoteBrief{Plan: "motor", Coverages: []string{holidayRider}}
	_, reply := e.prepareQuoteRevision(&Turn{ID: "mention", Transcript: "节假日翻倍"}, revisionCall(`{"config":{"假日三者翻倍险":true}}`))
	if !strings.Contains(reply, "information_only") || e.tools.quoteRevision != nil {
		t.Fatal(reply)
	}
	e.history = []provider.Message{{Role: provider.RoleUser, Content: "节假日翻倍。"}, {Role: provider.RoleAssistant, Content: "您要加上吗？"}}
	add := &Turn{ID: "add", Transcript: "加加"}
	req := provider.LLMRequest{Tools: []json.RawMessage{json.RawMessage(`{}`)}}
	e.applyQuoteTurnPolicy(add, &req)
	if req.ToolChoice == nil {
		t.Fatal("add must register the rider")
	}
	_, reply = e.prepareQuoteRevision(add, revisionCall(`{"config":{"三者险":"400万"}}`))
	p := e.tools.quoteRevision
	if p == nil || p.Config[holidayRider] != true || p.Selection["三者险"] != "200万" {
		t.Fatal(reply)
	}
	for _, text := range []string{"保额吧。", "那不是保费，那是保额。", "最高能赔多少？", "对呀，我的意思说他最高能赔多少。"} {
		for _, bad := range []string{confirmationArgs(p.ID, "confirm"), confirmationArgs(p.ID, "cancel"), `{}`, `{"config":{"三者险":"300万"}}`} {
			_, reply = e.prepareQuoteRevision(&Turn{ID: "question", Transcript: text}, revisionCall(bad))
			if !strings.Contains(reply, "information_only") || e.tools.quoteRevision != p || e.tools.confirmedRevision != "" {
				t.Fatalf("%s: %s", text, reply)
			}
		}
	}
	call, reply := e.prepareQuoteRevision(&Turn{ID: "yes", Transcript: "确认报价"}, revisionCall(confirmationArgs(p.ID, "confirm")))
	if reply != "" || !strings.Contains(call.Arguments, `"假日三者翻倍险":true`) {
		t.Fatal(call, reply)
	}
	e.history = append(e.history, provider.Message{Role: provider.RoleUser, Content: "精神损害险呢？"})
	if e.addingHolidayRider("加加") {
		t.Fatal("holiday topic leaked")
	}
	e.history = e.history[:2]
	e.tools.quoteBrief.Coverages = nil
	_, reply = e.prepareQuoteRevision(add, revisionCall(`{"config":{"假日三者翻倍险":true}}`))
	if !strings.Contains(reply, "unsupported_selection") {
		t.Fatal(reply)
	}
}
