package duplex

import (
	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/chuanmingliu/golive/internal/tools"
	"strings"
	"testing"
)

func TestPartialQuoteHandoff(t *testing.T) {
	e := confirmationEngine()
	e.tools.quoteBrief = &tools.QuoteBrief{Plan: "motor", Plans: map[string]tools.QuoteSelectionSchema{"motor": {Options: map[string][]string{passengerMedical: {"2万", "20万"}, "三者险": {"300万"}, "乘客责任险": {"10万"}}}}}
	e.history = []provider.Message{{Role: provider.RoleAssistant, Content: "可以把乘客责任险提到每座10万，再加上医保外用药责任险。"}, {Role: provider.RoleAssistant, Content: "三者险现在选的是200万，就是赔第三方的，人伤和物损都管，交强险不够的部分由它来补。您跑高速多的话，可以提到300万，我按这个给您登记一下，您看行吗？"}}
	ref := e.partialQuoteChanges("按照刚才说的，直接报一下。")
	if ref["三者险"] != "300万" || ref["乘客责任险"] != "10万" {
		t.Fatal(ref)
	}
	e.history = []provider.Message{{Role: provider.RoleAssistant, Content: "想按三者300万、乘客险每座10万加医保外用药重新算，我这就给您登记报价，您确认按这个来吗？"}}
	step := func(id, text, args string) string {
		_, reply := e.prepareQuoteRevision(&Turn{ID: id, Transcript: text}, revisionCall(args))
		return reply
	}
	if r := step("accept", "好。", `{}`); !strings.Contains(r, "needs_medical_selection") {
		t.Fatal(r)
	}
	p := e.tools.quoteRevision
	if !p.NeedsMedical || p.Config["三者险"] != "300万" || p.Config["乘客责任险"] != "10万" || len(p.Config) != 2 {
		t.Fatal(p)
	}
	if r := step("premature", "直接报价", confirmationArgs(p.ID, "confirm")); !strings.Contains(r, "needs_medical_selection") {
		t.Fatal(r)
	}
	if r := step("scope", "乘客医保外。", `{"config":{"医保外用药责任险-乘客":"2万"}}`); !strings.Contains(r, "needs_medical_selection") || p.MedicalScope != "乘客" {
		t.Fatal(r)
	}
	if r := step("limit", "二十万。", `{}`); !strings.Contains(r, "awaiting_confirmation") {
		t.Fatal(r)
	}
	p = e.tools.quoteRevision
	if p.NeedsMedical || p.Config[passengerMedical] != "20万" || len(p.Config) != 3 {
		t.Fatal(p)
	}
	call, reply := e.prepareQuoteRevision(&Turn{ID: "confirm", Transcript: "确认报价。"}, revisionCall(confirmationArgs(p.ID, "confirm")))
	if reply != "" || !strings.Contains(call.Arguments, "300万") || !strings.Contains(call.Arguments, "20万") {
		t.Fatal(call, reply)
	}
}
