package tools

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestUserPromptValidatesJinjaAndEventBranches(t *testing.T) {
	parse := func(template string) (UserPrompt, error) {
		data, _ := json.Marshal(map[string]any{"enabled": true, "template": template})
		return ParseUserPrompt(data)
	}
	c, err := parse("{% if events.product_page_opened %}页面已打开{% elif events.wechat_added %}已加微信{% endif %}")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		input UserPromptInput
		want  string
	}{
		{UserPromptInput{CallerText: "我打开了页面"}, ""},
		{UserPromptInput{WechatAdded: true}, "已加微信"},
		{UserPromptInput{WechatAdded: true, ProductPageOpened: true}, "页面已打开"},
	} {
		if got, err := c.Render(tc.input); err != nil || got != tc.want {
			t.Fatalf("render = %q, %v, want %q", got, err, tc.want)
		}
	}
	for _, bad := range []string{"", "{{ missing }}", "{% if events.wechat_added %}", "{{ 'x' * 999999999 }}", "{% for x in caller_text %}{{ x }}{% endfor %}"} {
		if _, err := parse(bad); err == nil {
			t.Errorf("accepted invalid template %q", bad)
		}
	}
}

func TestCRMInstructionsCarryOnlyBusinessVariables(t *testing.T) {
	const system = "synthetic caller"
	for _, tc := range []struct {
		vars      map[string]any
		wantPitch string
	}{
		{nil, ""},
		{map[string]any{"pitch": "example", "caller_text": "spoof", "event_list": "spoof"}, "example"},
	} {
		wire, err := CRMInstructions(system, tc.vars)
		if err != nil || strings.Contains(wire, "spoof") {
			t.Fatalf("encoded instructions = %q, %v", wire, err)
		}
		got, crm, vars, err := ReadCRMInstructions(wire)
		pitch, _ := vars["pitch"].(string)
		if err != nil || got != system || !crm || pitch != tc.wantPitch {
			t.Fatalf("decoded instructions = %q, %v, %v, %v", got, crm, vars, err)
		}
	}
	if got, crm, vars, err := ReadCRMInstructions(system); err != nil || got != system || crm || vars != nil {
		t.Fatalf("plain instructions = %q, %v, %v, %v", got, crm, vars, err)
	}
	if _, _, _, err := ReadCRMInstructions(crmVarsPrefix + "bad json\n" + system); err == nil {
		t.Fatal("accepted invalid variables")
	}
}

func TestUserPromptLargeDynamicTemplate(t *testing.T) {
	parse := func(body string) (UserPrompt, error) {
		raw, err := json.Marshal(map[string]any{"enabled": true, "template": body})
		if err != nil {
			t.Fatal(err)
		}
		return ParseUserPrompt(raw)
	}
	body := "{% if pitch == 'skip' %}" + strings.Repeat("x", 10000) + "{% endif %}{{ caller_text }} {{ pitch }} {{ rg_chat_history[0].content }} {{ event_type }}"
	cfg, err := parse(body)
	if err != nil {
		t.Fatal(err)
	}
	input := UserPromptInput{CallerText: "question", Business: map[string]any{"pitch": "detail", "caller_text": "spoof"}, PreviousAssistant: "last", TrackingStage: "stage"}
	if got, err := cfg.Render(input); err != nil || got != "question detail last stage" {
		t.Fatalf("dynamic guidance = %q, %v", got, err)
	}
	if _, err := parse(strings.Repeat("x", userTemplateLimit+1)); err == nil {
		t.Fatal("accepted oversized template")
	}
}
