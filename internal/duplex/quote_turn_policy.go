package duplex

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/chuanmingliu/golive/internal/tools"
)

// Match a single affirmative liability selection. Questions, alternative limits,
// and third-party medical riders follow the normal clarification path.
var liabilitySelection = regexp.MustCompile(`^(?:(?:嗯|那|不不不|三十星|你|请|把|再把|我要|你给我)[，,、 ]*)*三者险(?:保额)?(?:要)?(?:调成|调到|调整到|改成|改为|提高到|配个|选)?([0-9一二两三四五六七八九十百]+万)(?:吧|其他不变)?[。！! ]*$`)

func liabilityLimit(text string) string {
	match := liabilitySelection.FindStringSubmatch(strings.TrimSpace(text))
	if match == nil {
		return ""
	}
	return spokenMedicalValue(match[1])
}

// Resolve an elliptical choice against the actual staged or quoted variants.
// An identity question leaves the comparison intact. A new coverage topic
// clears requestedLiability, so a rider limit cannot select a main policy.
func (e *Engine) comparedLiabilityOption(text string) (selected map[string]any, clarify bool) {
	tiers := e.requestedLiability.tiers
	if !strings.ContainsAny(text, "选定") || strings.Contains(text, "三者") || !liabilityAmount.MatchString(text) {
		return nil, false
	}
	var comparison struct{ Configs []map[string]any }
	if pending := e.tools.quoteRevision; pending != nil {
		if len(pending.Configs) == 1 && pending.Configs[0]["三者险"] != nil {
			// A proposed hypothetical is not evidence of a priced choice.
			return nil, true
		}
		if len(tiers) == 0 || len(pending.Configs) < 2 {
			return nil, false
		}
		memory, _ := e.memorySnapshot()
		if !e.quoteRevisionCurrent(pending, memory) {
			return nil, true
		}
		comparison.Configs = pending.Configs
	} else if last := e.tools.lastResult; last != nil && last.Tool.Name == "quote_total" {
		if json.Unmarshal(last.Request.Arguments, &comparison) != nil || len(comparison.Configs) == 0 {
			return nil, false
		}
		if len(comparison.Configs) == 1 {
			option := comparison.Configs[0]
			if option["三者险"] == nil {
				return nil, false
			}
			// For a single alternative the topic cache can still hold that
			// alternative when the caller repeats the base. A unique amount
			// matching the verified base is no change, never a new proposal.
			if limits := spokenLimits(text); len(limits) == 1 {
				base := canonicalLiabilityAmount(text[limits[0][0]:limits[0][1]])
				if base != "" && option["三者险"] != base && e.verifiedComparedTier(base) != nil {
					return nil, false
				}
			}
			tier := standaloneComparisonChoice(text)
			if tier == "" || len(tiers) != 1 || tiers[0] != tier || option["三者险"] != tier || e.verifiedComparedTier(tier) == nil {
				return nil, true
			}
			return option, false
		}
		// A split ASR comparison may never have populated the spoken tier
		// cache. Only a current, confirmed comparison can supply that context.
		ts := e.tools
		if len(tiers) == 0 && (e.requestedLiability.displaced || last.ID == "" || last.ID != ts.quoteTaskID ||
			ts.confirmedRevision == "" || len(last.Request.Memory) == 0) {
			return nil, false
		}
		if last.Cancelled() || last.Result.Err != nil || tools.ResultStatus(last.Result.Output) != "quote" ||
			(last.ID != "" && ts.quoteTaskID != "" && (last.ID != ts.quoteTaskID || ts.quoteTaskRevision != ts.quoteRevisionSerial)) {
			return nil, true
		}
		if len(last.Request.Memory) > 0 {
			memory, version := e.memorySnapshot()
			if last.Request.QuotePlanVersion != e.quotePlanVersion(last.Tool.Name) ||
				(last.Request.MemoryVersion != version && !quoteResultMatchesMemory(last, memory)) {
				return nil, true
			}
		}
	} else {
		return nil, false
	}
	tier := spokenComparisonChoice(text)
	if tier == "" || (len(tiers) > 0 && !slices.Contains(tiers, tier)) || !slices.Contains(e.liabilityOptions(), tier) {
		return nil, true
	}
	for _, option := range comparison.Configs {
		if option["三者险"] == tier {
			if selected != nil {
				return nil, true // two variants with this limit need clarification
			}
			selected = option
		}
	}
	return selected, selected == nil
}

const clarifyComparison = "尚未明确选中唯一方案。按来电人的问题回答或核实要选哪一档，保留原方案，不登记、不确认、不计算。"

var uncertainQuoteReply = regexp.MustCompile(`^不用(?:你|您)?先(?:那么|这么|那样|这样)算(?:的|了)?$`)

const clarifyQuoteReply = "刚才的回答可能表示不用再改，也可能表示先不算。保留待确认方案，不提交、不取消。只核实一句：您是想按刚才的方案算，还是先不算？"

func (e *Engine) unclearQuoteConsent(text string) bool {
	return e.tools.quoteRevision != nil && uncertainQuoteReply.MatchString(NormalizePhrase(text)) && e.askedForMoreQuoteChanges(text)
}

var quoteApproval = regexp.MustCompile(`^(?:(?:嗯|呃|对|好)[，。！!、 ]*)*(?:没有(?:了|其他要(?:改|调整)的)?|就这样吧|(?:你|您)?(?:先|直接)?算(?:一下)?吧|确认报价)[。！! ]*$`)

const holidayRider = "假日三者翻倍险"
const coverageAnswer = "回答来电人问的保额或赔付上限。依据刚谈到的险种和待确认方案逐项说明；保费是价格，保额是责任限额。勿把不同责任的限额相加并承诺一次事故的赔付。若险种不明确先问指哪项。保留待确认方案，本轮不登记、不确认、不计算。"

// A question about available limits is not an instruction to change the
// pending quote. Match the entire utterance so a second request still wins.
var limitChoiceQuestion = regexp.MustCompile(`^(?:喂|诶|哎|哦|嗯|那|啊|请问|这个)*(?:三者险?|第三者责任险|车损险|司机险|乘客险|座位险|驾乘险|医保外用药险?)?(?:的)?(?:保额|额度|限额)?(?:只能|只有|就只有|就只能)(?:选|保|买|到|保到|选到)?[0-9一二两三四五六七八九十百千万]+(?:这(?:一)?档)?(?:吗|嘛|么|啊|呀)$`)

var coverageLimitQuestion = regexp.MustCompile(`(?:最高|最多)(?:可以|能|可)?(?:赔付|赔偿|赔|报销)(?:到)?多少|^(?:嗯|哦|那)?(?:不是保费(?:那|这个)?是)?保额(?:吧|呢|啊|是多少|是多少呢)?$`)
var holidaySubject = regexp.MustCompile(`^(?:那个|还有那个)?(?:节假日翻倍(?:险)?|假日三者翻倍险)$`)
var addedPriceQuestion = regexp.MustCompile(`^(?:嗯|那|你|给我|您|加)*(?:加完|加上)(?:的)?(?:价格|保费)(?:怎么了|多少|呢|怎么算)?$`)
var addRider = regexp.MustCompile(`^(?:嗯|好|好的)?(?:加加|加上|加上吧|加吧|加进去|加)$`)

func (e *Engine) addingHolidayRider(text string) bool {
	if !addRider.MatchString(NormalizePhrase(text)) {
		return false
	}
	// Only bind an elliptical add to the immediately preceding caller topic.
	offered := false
	sawAssistant := false
	for i := len(e.history) - 1; i >= 0; i-- {
		m := e.history[i]
		if m.Role == provider.RoleAssistant && m.Content != "" && !sawAssistant {
			sawAssistant = true
			offered = (strings.Contains(m.Content, "节假日翻倍") || strings.Contains(m.Content, holidayRider)) &&
				strings.Contains(m.Content, "加") && !strings.ContainsAny(m.Content, "或还选")
		}
		if m.Role != provider.RoleUser {
			continue
		}
		parts := strings.Split(m.Content, "\n")
		for j := len(parts) - 1; j >= 0; j-- {
			previous := NormalizePhrase(parts[j])
			if previous == "" || previous == NormalizePhrase(text) {
				continue
			}
			return holidaySubject.MatchString(previous) || (offered && (strings.Contains(previous, "节假日翻倍") || strings.Contains(previous, holidayRider) || addedPriceQuestion.MatchString(previous)))
		}
	}
	return false
}
func (e *Engine) offersHolidayRider() bool {
	brief, ok := e.activeQuoteBrief()
	return ok && slices.Contains(brief.Coverages, holidayRider)
}

func (e *Engine) applyQuoteTurnPolicy(turn *Turn, req *provider.LLMRequest) {
	if e.quoteConversation() && turn.waitingTask == "" && !turn.Scripted && turn.questionPrefix == "" &&
		limitChoiceQuestion.MatchString(NormalizePhrase(turn.Transcript)) {
		req.Tools, req.ToolChoice, req.ParallelToolCalls = nil, nil, nil
		req.Messages = append(req.Messages, provider.Message{Role: provider.RoleSystem, Content: "来电人只问保额是否有其他档位。根据当前险种和可选档位直接回答，险种不明再简短澄清。不要改方案、发起比较或报价。"})
		return
	}

	if !e.confirmsQuoteRevisions() || !e.hasQuotedSelection() || turn.waitingTask != "" || turn.Transcript == "" {
		return
	}
	text := strings.TrimSpace(turn.Transcript)
	note := ""
	force := false
	pending := e.tools.quoteRevision
	pairedLimit := e.pairedRiderLimit(text)
	choice, clarifyChoice := e.comparedLiabilityOption(text)
	switch {
	case e.unclearQuoteConsent(text):
		note = clarifyQuoteReply
	case coverageLimitQuestion.MatchString(NormalizePhrase(text)):
		note = coverageAnswer
	case e.partialQuoteChanges(text) != nil:
		note = medicalScopeQuestion + "现在必须调用 quote_total 登记两项明确主险。"
		force = true
	case pending != nil && pending.NeedsMedical:
		note = medicalScopeQuestion + "若来电人补充了范围或档位，用 quote_total 保存；其他发言不可提交计算。"
		scope, _ := medicalScopeAnswer(text, pending.MedicalScope)
		force = scope != ""
	case holidaySubject.MatchString(NormalizePhrase(text)), e.addingHolidayRider(text):
		if !e.offersHolidayRider() {
			note = "当前活动目录无法提供假日三者翻倍险。不要登记或计算。"
		} else if e.addingHolidayRider(text) {
			note = "来电人要加刚提到的假日三者翻倍险。立即调用 quote_total 登记 config={\"假日三者翻倍险\":true}。保留平日三者险档位，等来电人另行确认再报价。"
			force = true
		} else {
			note = "节假日翻倍指本方案的假日三者翻倍险。按活动目录解释保障并询问是否加上，本轮不修改方案。"
		}
	case pending != nil && pending.TurnID != turn.ID && len(e.tools.unresolvedQuoteRequests) == 0 && e.callerApprovesQuote(text, pending):
		note = "来电人明确确认刚才已登记的范围。现在调用 quote_total，revision_action=confirm，revision_id=" + pending.ID + "。只在工具接受任务后说正在计算。"
		force = true
	case clarifyChoice:
		note = clarifyComparison
	case choice != nil:
		note = "来电人从刚才比较的方案中选了三者险" + choice["三者险"].(string) + "这一档。用 quote_total 只登记选中的方案，保留其他保障，等待后续确认，不再比较。"
		force = true
	case liabilityLimit(text) != "" && slices.Contains(e.quoteSchema().Options["三者险"], liabilityLimit(text)):
		note = "来电人明确选择三者险" + liabilityLimit(text) + "。现在用 quote_total 登记这项变更，复述待确认范围，等待后续确认。"
		force = true
	case namesOnlyPairedRiders(text):
		note = "来电人指的是司机与乘客两项医保外附加险。只问这两项分别或共同要配多少保额；尚未给出档位，不登记或计算，不调整座位主险。"
	case pairedLimit != "":
		config := pairedRiderConfig(pairedLimit)
		schema := e.quoteSchema()
		if len(schema.Options[driverMedical]) == 0 || len(schema.Options[passengerMedical]) == 0 {
			return
		}
		if note = e.unsupportedRevisionTier(config, nil); note == "" {
			args, _ := json.Marshal(config)
			note = "现在调用 quote_total 一次，同时登记两项附加险 config=" + string(args) + "。登记后询问是否确认报价。保留原主险和其他险种。"
			force = true
		}
	default:
		limit, explicit := medicalLimitRequest(text)
		if explicit && limit != "" && len(interruptedCoverageNames(text)) == 1 {
			options := e.quoteSchema().Options[thirdPartyMedical]
			if len(options) > 0 && !slices.Contains(options, limit) {
				note = "当前三者医保外用药不提供来电人所说的档位。请告诉来电人已配置的可选档位：" + strings.Join(options, "、") + "，请对方选择。不要计算或替对方改档。"
			} else if slices.Contains(options, limit) {
				args, _ := json.Marshal(map[string]any{thirdPartyMedical: limit})
				note = "这是明确的三者医保外用药调整。现在调用 quote_total 登记 config=" + string(args) + "。如有对应的未登记 request_id 一并处理。等待工具返回登记结果后再复述和询问确认。"
				force = true
			}
		}
	}
	if note != "" {
		req.Messages = append(req.Messages, provider.Message{Role: provider.RoleSystem, Content: note})
	}
	if force && len(req.Tools) > 0 && (req.ToolChoice == nil || req.ToolChoice == "auto") {
		req.ToolChoice = map[string]any{"type": "function", "function": map[string]string{"name": "quote_total"}}
	}
}

func (e *Engine) callerApprovesQuote(text string, pending *pendingQuoteRevision) bool {
	return directQuoteApproval.MatchString(text) || (quoteApproval.MatchString(text) && e.quoteApprovalInContext(text)) || e.affirmedPairedRiders(text, pending)
}

// A short "没有" is consent only in response to the no-more-changes question.
func (e *Engine) quoteApprovalInContext(text string) bool {
	return !strings.Contains(text, "没有") || e.askedForMoreQuoteChanges("")
}

func (e *Engine) askedForMoreQuoteChanges(current string) bool {
	for i := len(e.history) - 1; i >= 0; i-- {
		msg := e.history[i]
		switch msg.Role {
		case provider.RoleAssistant:
			if msg.Content != "" {
				return strings.ContainsAny(msg.Content, "？?") &&
					(strings.Contains(msg.Content, "还有") || strings.Contains(msg.Content, "还需要")) &&
					strings.ContainsAny(msg.Content, "改调")
			}
		case provider.RoleUser:
			// onServerCalls records this turn before the revision guard runs.
			if current != "" && strings.TrimSpace(msg.Content) == strings.TrimSpace(current) {
				current = ""
				continue
			}
			return false
		}
	}
	return false
}

func (e *Engine) quotePricingStateNote() string {
	if !e.confirmsQuoteRevisions() || !e.hasQuotedSelection() {
		return ""
	}
	for _, task := range e.tools.tasks {
		if task.Tool.Name == "quote_total" && e.tools.quoteRevision == nil && len(e.tools.unresolvedQuoteRequests) == 0 {
			return "当前报价任务已提交。依据后台任务及实际工具结果说明状态，价格以返回结果为准。"
		}
	}
	return "当前没有与来电人新要求对应的在途报价。对话中先前说过“登记了”或“在算”不能作为依据。不得说还在算、快好了或让来电人继续等。未登记先登记，待确认先核对范围；问结果时说明目前的实际状态。活动目录未提供的险种、档位或组合，请说明不支持本次报价，告诉来电人相关可选保障或档位并请其选择。"
}

// Check configured tier values before saving a revision. CRM still validates
// the complete combination and its required fields before calculating.
func (e *Engine) unsupportedRevisionTier(config map[string]any, configs []map[string]any) string {
	options := e.quoteSchema().Options
	if len(options) == 0 {
		return ""
	}
	for _, variant := range append([]map[string]any{config}, configs...) {
		for name, value := range variant {
			tier, ok := value.(string)
			allowed := options[name]
			if ok && len(allowed) > 0 && !slices.Contains(allowed, tier) {
				return name + "当前不提供" + tier + "。请告诉来电人此保障可选：" + strings.Join(allowed, "、") + "，请对方选择；不要说已登记或正在计算。"
			}
		}
	}
	return ""
}
