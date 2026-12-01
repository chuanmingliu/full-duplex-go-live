package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestCoverageReviewOptionQueries(t *testing.T) {
	f := newFixture(t, nil)
	c := defaults()
	s := vehicleConcepts(t)
	c.Skills = append(c.Skills, s)
	if code, _ := f.request("PUT", "/admin/catalog", "admin-private", c, nil); code != 200 {
		t.Fatal(code)
	}
	for _, text := range []string{"座位险有哪些选项？座位还能调高吗？", "司机责任险有哪些选项？司机还能调高吗？", "划痕险有哪些档位？", "三者险有哪几档？", "司机责任险可选档位？", "乘客责任险有几档？", "车船税能代缴吗？", "假日三者翻倍险周末也算吗？", "医保外用药怎么选？", "司机医保有哪些档位？", "列出乘客医保全部选项", "麻烦回答一下假日三者翻倍险的问题。"} {
		t.Run(text, func(t *testing.T) {
			out := f.result("prompts/get", obj{"name": "outbound-turn", "arguments": obj{"event": "auto", "utterance": text}})
			found := false
			names := []string{}
			for _, raw := range out["messages"].([]any) {
				link := raw.(obj)["content"].(obj)
				names = append(names, link["name"].(string))
				found = found || link["name"] == s.Name
			}
			if !found {
				t.Fatalf("concepts skill missing; selected=%v", names)
			}
		})
	}
}

func TestAllCatalogNamesRouteToConcepts(t *testing.T) {
	raw, err := os.ReadFile("../../internal/motorcatalog/catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	var entries []struct {
		Name    string
		Aliases []string
	}
	if err = json.Unmarshal(raw, &entries); err != nil {
		t.Fatal(err)
	}
	c := defaults()
	c.Skills = append(c.Skills, vehicleConcepts(t))
	for _, e := range entries {
		for _, name := range append(e.Aliases, e.Name) {
			for _, query := range []string{name + "有哪些选项？", "列出" + name + "全部档位"} {
				skills, tools, err := c.selectTurn(turnInput{Event: "auto", Utterance: query})
				if err != nil || len(skills) != 1 || skills[0].Name != "vehicle_insurance_concepts" || len(tools) != 0 {
					t.Errorf("%s: skills=%d tools=%v err=%v", query, len(skills), tools, err)
				}
			}
		}
	}
}

func TestEveryCoverageChoiceViaMCP(t *testing.T) {
	raw, err := os.ReadFile("../../internal/motorcatalog/catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	var entries []struct {
		Name    string
		Options []string
	}
	if err = json.Unmarshal(raw, &entries); err != nil {
		t.Fatal(err)
	}
	f := newFixture(t, nil)
	c := defaults()
	c.Skills = append(c.Skills, vehicleConcepts(t))
	if code, _ := f.request("PUT", "/admin/catalog", "admin-private", c, nil); code != 200 {
		t.Fatal(code)
	}
	count := 0
	for _, e := range entries {
		options := e.Options
		if len(options) == 0 {
			options = []string{"投保"}
		}
		for _, option := range options {
			query := e.Name + "的" + option + "选项是什么意思？只解释，不报价。"
			out := f.result("prompts/get", obj{"name": "outbound-turn", "arguments": obj{"event": "auto", "utterance": query}})
			messages := out["messages"].([]any)
			if len(messages) != 1 || messages[0].(obj)["content"].(obj)["name"] != "vehicle_insurance_concepts" {
				t.Fatalf("wrong routing for %s", query)
			}
			resource := messages[0].(obj)["content"].(obj)
			body := f.result("resources/read", obj{"uri": resource["uri"]})["contents"].([]any)[0].(obj)["text"].(string)
			if !strings.Contains(body, "活动报价方案") {
				t.Fatal("catalog grounding missing")
			}
			count++
		}
	}
	if count != 77 {
		t.Fatalf("tested choices=%d", count)
	}
}

func TestRealCallCoverageRoutingGaps(t *testing.T) {
	c := defaults()
	c.Skills = append(c.Skills, vehicleConcepts(t))
	for _, tc := range []struct{ q, name string }{
		{"就是三者险都有几个档", "vehicle_insurance_concepts"},
		{"医保外用药大家一般选哪", "vehicle_insurance_concepts"},
		{"驾乘险和司机责任险有什么区别", "vehicle_insurance_concepts"},
		{"驾乘险现在多少钱", "vehicle_insurance_concepts"},
		{"三者五百万比三百万多多少", "motor-quotation"},
		{"医保费给我加个五十万", "motor-quotation"},
		{"三者险每个档位各多少钱", "motor-quotation"},
	} {
		t.Run(tc.q, func(t *testing.T) {
			skills, _, err := c.selectTurn(turnInput{Event: "auto", Utterance: tc.q})
			found := false
			for _, s := range skills {
				found = found || s.Name == tc.name
			}
			if err != nil || !found {
				t.Fatalf("missing %s: %v %v", tc.name, skills, err)
			}
		})
	}
	for _, q := range []string{"今天地铁票比昨天多多少", "不要报价，三者险有几个档", "医保外用药大家一般选哪"} {
		_, tools, err := c.selectTurn(turnInput{Event: "auto", Utterance: q})
		if err != nil || len(tools) > 0 {
			t.Fatalf("unrequested quotation %s: %v", q, tools)
		}
	}
}

func TestFollowupPriceAndWeChatRouting(t *testing.T) {
	c := defaults()
	c.Skills = append(c.Skills, vehicleConcepts(t))
	cases := []struct{ q, skill string }{
		{"今年续保大概多少钱？", "motor-quotation"},
		{"确认，就按三百万的方案报价。", "motor-quotation"},
		{"只比较三者险两百万和三百万的价格，其他不变。", "motor-quotation"},
		{"你那个三者险按照四百万算，然后其他的那个。", "motor-quotation"},
		{"三者就两百万吗？", "vehicle_insurance_concepts"},
		{"组合还能调整吗？三就是医保外之类的。", "vehicle_insurance_concepts"},
		{"你这个是在服务通知还是公众号啊？", "wechat-service-notification"},
		{"这个不能发短信，直接就对着加V是吧？", "wechat-service-notification"},
		{"我看一下你发过来了是吧。", "wechat-service-notification"},
		{"行，我加上了，你看到了吧。", "wechat-service-notification"},
	}
	for _, tc := range cases {
		t.Run(tc.q, func(t *testing.T) {
			skills, _, err := c.selectTurn(turnInput{Event: "auto", Utterance: tc.q, State: map[string]string{"wechat.status": "consented"}})
			found := false
			for _, s := range skills {
				found = found || s.Name == tc.skill
			}
			if err != nil || !found {
				t.Fatalf("missing %s", tc.skill)
			}
			if tc.skill == "wechat-service-notification" {
				for _, status := range []string{"", "unknown", "declined", "added"} {
					skills, _, _ := c.selectTurn(turnInput{Event: "auto", Utterance: tc.q, State: map[string]string{"wechat.status": status}})
					for _, s := range skills {
						if s.Name == tc.skill {
							t.Fatalf("bypassed state %s", status)
						}
					}
				}
			}
		})
	}
	for _, q := range []string{"地铁票多少钱", "今年地铁票多少钱", "不要报价，三者就两百万吗？", "三者险是什么保费？"} {
		_, tools, _ := c.selectTurn(turnInput{Event: "auto", Utterance: q})
		if len(tools) > 0 {
			t.Fatalf("unrequested quote %s", q)
		}
	}
}

func TestQuotationConfirmationRouting(t *testing.T) {
	c := defaults()
	for _, query := range []string{"三者险。你帮我对比一下，两百万、三百万、四百万分别是多少？", "车损也想再调整一下。"} {
		skills, _, err := c.selectTurn(turnInput{Event: "auto", Utterance: query})
		if err != nil || len(skills) != 1 || skills[0].Name != "motor-quotation" {
			t.Fatalf("confirmation routing failed for %q: %v", query, err)
		}
	}
}

func TestContextualQuotationFollowupRouting(t *testing.T) {
	c := defaults()
	for _, text := range []string{"三者的医保外调的调成最高吧。", "三者险。两百万、三百万、四百万，分别对比一下。", "待确认报价。嗯，你就按照这三种给我做个对比。", "就是最低报价多少钱啊。", "三者险。你这样吧，帮我调整到三百万吧。", "三者险。提高到四百万。", "我还想去掉车损险。", "车损险不要了。", "不带车损。", "待确认报价。没有其他要改的了。", "待确认报价。有。"} {
		skills, _, err := c.selectTurn(turnInput{Event: "auto", Utterance: text})
		if err != nil || len(skills) != 1 || skills[0].Name != "motor-quotation" {
			t.Errorf("%s: skills=%v err=%v", text, skills, err)
		}
	}
}
