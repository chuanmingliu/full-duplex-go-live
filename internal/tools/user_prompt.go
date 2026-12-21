package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/chuanmingliu/golive/internal/jinja"
)

const UserPromptName = "user-prompt"

const DefaultUserPrompt = `{"enabled":false,"template":""}`

const userTemplateLimit = 32 << 10

type UserPrompt struct {
	Version  int    `json:"-"`
	Enabled  bool   `json:"enabled"`
	Template string `json:"template"`
	compiled *jinja.Template
}

type UserPromptInput struct {
	CallerText        string
	PreviousAssistant string
	TrackingStage     string
	Business          map[string]any
	WechatAdded       bool
	ProductPageOpened bool
}

func ParseUserPrompt(raw []byte) (UserPrompt, error) {
	var c *UserPrompt
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return UserPrompt{}, err
	}
	if c == nil || dec.Decode(new(any)) != io.EOF {
		return UserPrompt{}, fmt.Errorf("user prompt must be a JSON object")
	}
	// The panel accepts either a Jinja body or the owner's pasted Python literal wrapper.
	if rest, ok := strings.CutPrefix(strings.TrimSpace(c.Template), `user_template = """`); ok && strings.HasSuffix(rest, `"""`) {
		c.Template = strings.TrimSuffix(rest, `"""`)
	}
	if len(c.Template) > userTemplateLimit {
		return UserPrompt{}, fmt.Errorf("user prompt template exceeds 32768 bytes")
	}
	if strings.TrimSpace(c.Template) == "" {
		if c.Enabled {
			return UserPrompt{}, fmt.Errorf("enter a Jinja template to enable the user prompt")
		}
		return *c, nil
	}
	tpl, err := jinja.ParseConditional(c.Template)
	if err != nil {
		return UserPrompt{}, err
	}
	for _, name := range tpl.Names() {
		if _, ok := userPromptVars(UserPromptInput{})[name]; !ok && name != "namespace" && name != "range" {
			return UserPrompt{}, fmt.Errorf("unknown user prompt variable %q", name)
		}
	}
	c.compiled = tpl
	validation := *c
	validation.Enabled = true
	for _, opened := range []bool{false, true} {
		for _, added := range []bool{false, true} {
			if _, err := validation.Render(UserPromptInput{CallerText: "示例问题", WechatAdded: added, ProductPageOpened: opened}); err != nil {
				return UserPrompt{}, err
			}
		}
	}
	return *c, nil
}

func FetchUserPrompt(ctx context.Context, base, token string) (UserPrompt, error) {
	body, version, err := fetchVoiceConfig(ctx, base, token, UserPromptName)
	if err != nil {
		return UserPrompt{}, err
	}
	c, err := ParseUserPrompt(body)
	c.Version = version
	return c, err
}

func (c UserPrompt) Render(input UserPromptInput) (string, error) {
	if !c.Enabled || c.compiled == nil {
		return "", nil
	}
	return c.renderVars(userPromptVars(input))
}

func (c UserPrompt) renderVars(vars map[string]any) (string, error) {
	rendered, err := c.compiled.Render(vars)
	if err != nil {
		return "", err
	}
	if len(rendered) > 8192 {
		return "", fmt.Errorf("rendered user prompt exceeds 8192 bytes")
	}
	return strings.TrimSpace(rendered), nil
}

// Preview values overlay a synthetic turn only. Live transcript, history and tracking
// events always come from the call.
func (c UserPrompt) Preview(supplied map[string]any) (string, error) {
	if !c.Enabled || c.compiled == nil {
		return "", nil
	}
	vars := userPromptVars(UserPromptInput{})
	for k, v := range supplied {
		if _, known := vars[k]; known {
			vars[k] = v
		}
	}
	return c.renderVars(vars)
}

func (c UserPrompt) Names() []string {
	var names []string
	if c.compiled != nil {
		known := userPromptVars(UserPromptInput{})
		for _, k := range c.compiled.Names() {
			if _, ok := known[k]; ok {
				names = append(names, k)
			}
		}
	}
	return names
}

var userBusinessNames = []string{"generate_mode", "current_stage_objective", "pitch", "relevant_faqs", "carFiveQuoteFormat", "vehicleQuotationQueryResultFormat", "window_t", "preset2gen", "rg_node_id", "rg_node_id_list"}

func UserBusinessVars(vars map[string]any) map[string]any {
	out := map[string]any{}
	for _, k := range userBusinessNames {
		if v, ok := vars[k]; ok && v != nil {
			out[k] = v
		}
	}
	return out
}

func userPromptVars(input UserPromptInput) map[string]any {
	text := []rune(input.CallerText)
	current := string(text[:min(len(text), 1024)])
	events := []any{}
	if input.WechatAdded {
		events = append(events, "addV")
	}
	if input.TrackingStage == "" && input.ProductPageOpened {
		events = append(events, "VUB-WebViewExposured-login_view_quotation")
	} else if input.TrackingStage != "" {
		events = append(events, input.TrackingStage)
	}
	vars := map[string]any{
		"caller_text": current, "current_content": current, "event_list": events, "event_type": input.TrackingStage,
		"rg_chat_history": []any{map[string]any{"content": input.PreviousAssistant}},
		"events":          map[string]any{"wechat_added": input.WechatAdded, "product_page_opened": input.ProductPageOpened},
	}
	for _, key := range userBusinessNames {
		vars[key] = input.Business[key]
	}
	if vars["rg_node_id_list"] == nil {
		vars["rg_node_id_list"] = []any{}
	}
	return vars
}
