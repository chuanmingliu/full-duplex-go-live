package duplex

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/chuanmingliu/golive/internal/tools"
)

const quoteConfirmationInstructions = `本通话开启后续报价确认。已有报价后，客户改保障、问新方案价格或要求比较档位，都先简短复述待报价范围并自然询问是否还有其他保障要调整，并在同一轮必须调用一次 quote_total 登记，不能只问不保存；这时只保存，不启动计算。已有待确认范围时，客户每次增加或删除保障，必须先调用 quote_total 更新登记，再依据返回的完整待确认范围复述；口头说已调整不等于保存。例如已有三者300万待确认，客户说“我还想去掉车损险”，先传 config={"车损险":false}，不能沿用旧 revision_id 直接确认。修改选定方案用 config；假设或比较用 configs（全部档位也可用 compare_coverage），确认比较不会修改已选方案。收到 awaiting_confirmation 后，本轮已经问过就不要重复，否则补问。后续修改比较范围时传完整更新后的 configs；改为选定一个方案才用 config。只说具体险种和选项，不概括改动项数；结合上下文变换措辞，不机械重复上一句，不说已经在计算。只有客户在后续发言明确确认报价范围全部确定，才传 revision_action="confirm" 和当前 revision_id，不再传 config/configs。按上一问理解回答：“还有别的要改吗”的“有”表示还有改动，“没有了，就这样”表示结束调整。含糊回答先澄清，不从沉默或无关肯定推断同意。客户仅说“车损再改改”或“算一下这些”且具体选项尚不明确时，先按活动目录问清是否投保等具体选择，不能猜测保额或直接计算。取消用 revision_action="cancel" 和当前 revision_id。不得用 update_memory.quote 绕过确认。首次报价仍用原流程。确认后计算中的简短回应由你按上下文表达，避免重复固定等待话术。`

const quoteRevisionSaved = `本次提交已登记，尚未计算。不要重复提交已登记的相同参数或已处理的 request_id。若主提示仍列有尚未登记的要求，先处理其余要求；否则直接依据 pending_revision 复述具体保障和选项，自然询问还有哪些保障需要调整，等待来电人的下一次发言。本轮已经完整问过就结束，不重复询问。不概括调整项数，不说正在计算。`

type pendingQuoteRevision struct {
	comparisonSource *tools.Task      // verified before staging pauses the delivery
	ResumeBreakdown  bool             `json:"-"`
	NeedsMedical     bool             `json:"needs_medical_scope_or_limit,omitempty"`
	MedicalScope     string           `json:"medical_scope,omitempty"`
	ID               string           `json:"revision_id"`
	Config           map[string]any   `json:"config,omitempty"`
	Selection        map[string]any   `json:"selection,omitempty"`
	Configs          []map[string]any `json:"configs,omitempty"`
	Memory           json.RawMessage  `json:"-"`
	PlanVersion      int              `json:"-"`
	TurnID           string           `json:"-"`
	readback         *stageReadback
}

func (e *Engine) confirmsQuoteRevisions() bool {
	if e.tools == nil {
		return false
	}
	speech := e.tools.byName["quote_total"].Speech
	return e.tools.memory != nil && speech != nil && speech.ConfirmRevisions
}

func (e *Engine) hasQuotedSelection() bool {
	result := e.tools.lastResult
	return e.tools.quotedSelection || e.tools.confirmedRevision != "" || (result != nil && result.Tool.Name == "quote_total" && tools.ResultStatus(result.Result.Output) == "quote")
}

func quoteConfirmationParameters(raw json.RawMessage) json.RawMessage {
	var schema map[string]any
	if json.Unmarshal(raw, &schema) != nil || schema == nil {
		return raw
	}
	props, ok := schema["properties"].(map[string]any)
	if !ok {
		props = map[string]any{}
		schema["properties"] = props
	}
	props["revision_action"] = map[string]any{"type": "string", "enum": []string{"confirm", "cancel"}, "description": "Only after a later caller turn confirms the pending pricing scope, or cancels it. Omit config/configs/compare_coverage."}
	props["resolved_request_ids"] = map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "IDs of interrupted quotation requests reconciled by this config/configs update. Use the exact request_id values from the host. May also accompany cancel when no pending revision exists. Never use with confirm."}
	props["revision_id"] = map[string]any{"type": "string", "description": "Exact current pending revision_id returned by this host."}
	if required, ok := schema["required"].([]any); ok {
		filtered := make([]any, 0, len(required))
		for _, name := range required {
			if name != "config" {
				filtered = append(filtered, name)
			}
		}
		schema["required"] = filtered
	}
	out, _ := json.Marshal(schema)
	return out
}

// Confirmed follow-up requests use generated acknowledgment. First quotes
// retain their configured speech and ready-result suppression.
func (e *Engine) confirmationTool(t tools.Tool, c provider.ToolCall) tools.Tool {
	if c.Name != "quote_total" || !e.confirmsQuoteRevisions() {
		return t
	}
	if confirmedQuoteCall(c) {
		t.Ack = ""
	}
	return t
}

// A first quotation often hits the prefetched plan. Even with no configured
// prehook, give the result a chance to arrive before generating waiting speech.
func (e *Engine) waitBeforeTaskAck(t tools.Tool, c provider.ToolCall) bool {
	return t.Ack != "" || c.Name == "quote_total" && (!e.hasQuotedSelection() || e.confirmsQuoteRevisions() && confirmedQuoteCall(c))
}

func confirmedQuoteCall(c provider.ToolCall) bool {
	var args struct {
		Action string `json:"revision_action"`
	}
	return c.Name == "quote_total" && json.Unmarshal([]byte(c.Arguments), &args) == nil && args.Action == "confirm"
}

func (e *Engine) quoteConfirmationPrompt() string {
	if !e.confirmsQuoteRevisions() {
		return ""
	}
	text := "\n【二次报价确认规则】" + quoteConfirmationInstructions
	if priced := e.tools.lastPricedQuote; priced != nil && e.pendingQuoteID() == "" {
		raw, _ := json.Marshal(priced)
		text += "\n【上次成功报价，只对应所列保障】" + string(raw)
	}
	if pending := e.tools.quoteRevision; pending != nil {
		raw, _ := json.Marshal(pending)
		text += "\n【待确认报价范围，尚未计算】" + string(raw)
	}
	return text + e.unresolvedQuotePrompt()
}

func revisionReply(status, note string, pending *pendingQuoteRevision) string {
	raw, _ := json.Marshal(map[string]any{"status": status, "note": note, "pending_revision": pending})
	return string(raw)
}

// ASR can turn the short request after "when you've calculated it" into
// unclear words. Do not silently treat that as a delivery instruction.
// The model can clarify, but it cannot replace a confirmed comparison on
// that evidence. Explicit changes and independent questions stay separate.
var unclearStatusTail = regexp.MustCompile(`^(?:请问|那)?(?:你|您)?(?:核算|算)(?:好|完)(?:了|后|以后)?[，, ]*([\p{Han}]{1,2})我[？?。.]?$`)

func (e *Engine) unclearComparisonStatus(turn *Turn) bool {
	ts := e.tools
	if turn == nil || turn.questionPrefix != "" || ts.confirmedRevision == "" || ts.quoteTaskSingleRevision {
		return false
	}
	m := unclearStatusTail.FindStringSubmatch(strings.TrimSpace(turn.originalRequest()))
	if m == nil || strings.ContainsAny(m[1], "选改换调加减删去别停撤消不要按") {
		return false
	}
	task := e.currentQuoteTask()
	if task == nil || task.ID != ts.quoteTaskID {
		return false
	}
	var scope struct{ Configs []json.RawMessage }
	return json.Unmarshal(task.Request.Arguments, &scope) == nil && len(scope.Configs) > 0
}

// Runs on the engine loop before memory mutation or any pricing dispatch.
// The model interprets contextual consent; this guard binds it to a pending
// selection, a later caller turn, and unchanged pricing inputs.
func (e *Engine) prepareQuoteRevision(turn *Turn, call provider.ToolCall) (provider.ToolCall, string) {
	if call.Name != "quote_total" || !e.confirmsQuoteRevisions() {
		return call, ""
	}
	if e.unclearComparisonStatus(turn) {
		return call, revisionReply("information_only", "已有确认的报价对比，来电人后半句不清楚。保留原任务，必要时简短澄清，不新增或确认改动。", nil)
	}
	var args struct {
		Config   map[string]any   `json:"config"`
		Configs  []map[string]any `json:"configs"`
		Action   string           `json:"revision_action"`
		ID       string           `json:"revision_id"`
		Resolved []string         `json:"resolved_request_ids"`
	}
	if json.Unmarshal([]byte(call.Arguments), &args) != nil {
		return call, revisionReply("invalid", "报价参数无法解析，请纠正参数。", nil)
	}
	// For a single explicit limit on the two named riders, bind the tool's
	// arguments to that caller selection. A model can otherwise pick a parent
	// liability policy or omit one rider despite being routed to quote_total.
	var choice map[string]any
	if e.hasQuotedSelection() {
		if e.unclearQuoteConsent(turn.Transcript) {
			return call, revisionReply("awaiting_confirmation", clarifyQuoteReply, e.tools.quoteRevision)
		}
		text := NormalizePhrase(turn.Transcript)
		if coverageLimitQuestion.MatchString(text) || holidaySubject.MatchString(text) {
			return call, revisionReply("information_only", "这是保障咨询，待确认方案保持原样。回答保障问题，等待明确确认报价。", e.tools.quoteRevision)
		}
		if e.addingHolidayRider(turn.Transcript) {
			if !e.offersHolidayRider() {
				return call, revisionReply("unsupported_selection", "活动目录没有提供假日三者翻倍险。", e.tools.quoteRevision)
			}
			args.Config = map[string]any{holidayRider: true}
			args.Configs, args.Action, args.ID, args.Resolved = nil, "", "", nil
		}
		if namesOnlyPairedRiders(turn.Transcript) && (e.tools.quoteRevision == nil || !e.tools.quoteRevision.NeedsMedical) {
			return call, revisionReply("needs_limit", "先问清司机和乘客医保外用药要配哪个档位，收到具体额度后再登记。", e.tools.quoteRevision)
		}
		var clarify bool
		choice, clarify = e.comparedLiabilityOption(turn.Transcript)
		if clarify {
			return call, revisionReply("information_only", clarifyComparison, e.tools.quoteRevision)
		}
		if choice != nil {
			args.Config, args.Configs, args.Action, args.ID = choice, nil, "", ""
		} else if limit := liabilityLimit(turn.Transcript); limit != "" && len(e.quoteSchema().Options["三者险"]) > 0 {
			args.Config = map[string]any{"三者险": limit}
			args.Configs, args.Action, args.ID = nil, "", ""
			for _, request := range e.tools.unresolvedQuoteRequests {
				if liabilityLimit(request.Text) != "" && !slices.Contains(args.Resolved, request.ID) {
					args.Resolved = append(args.Resolved, request.ID)
				}
			}
		}
		if limit := e.pairedRiderLimit(turn.Transcript); limit != "" {
			schema := e.quoteSchema()
			if len(schema.Options[driverMedical]) == 0 || len(schema.Options[passengerMedical]) == 0 {
				return call, revisionReply("unsupported_selection", "当前报价目录没有同时提供司机和乘客医保外附加险。", e.tools.quoteRevision)
			}
			args.Config = pairedRiderConfig(limit)
			// Recover a clearly named main-policy request retained during an interruption.
			// Never resolve unrelated IDs or choose between conflicting limits.
			var primary string
			for _, request := range e.tools.unresolvedQuoteRequests {
				value := liabilityLimit(request.Text)
				if value == "" {
					continue
				}
				if primary != "" && primary != value {
					return call, revisionReply("unresolved_changes", "三者险有不同的待登记保额。请向来电人核对三者险保额和两项医保外档位，再登记完整方案。", e.tools.quoteRevision)
				}
				primary = value
				if !slices.Contains(args.Resolved, request.ID) {
					args.Resolved = append(args.Resolved, request.ID)
				}
			}
			if primary != "" {
				if !slices.Contains(schema.Options["三者险"], primary) {
					return call, revisionReply("unsupported_selection", "请核对当前目录可选的三者险保额。", e.tools.quoteRevision)
				}
				args.Config["三者险"] = primary
			}
			args.Configs, args.Action, args.ID = nil, "", ""
		}
	}
	openMedical := false

	if e.hasQuotedSelection() {
		if clear := e.partialQuoteChanges(turn.Transcript); clear != nil {
			args.Config, args.Configs, args.Action, args.ID = clear, nil, "", ""
			openMedical = true
		} else if pending := e.tools.quoteRevision; pending != nil && pending.NeedsMedical && args.Action != "cancel" {
			if text := NormalizePhrase(turn.Transcript); text == "医保外先不加" || text == "不加医保外" || text == "医保外不要了" {
				pending.NeedsMedical = false
				pending.MedicalScope = ""
				e.tools.quoteRevisionSerial++
				pending.ID = fmt.Sprintf("revision-%d", e.tools.quoteRevisionSerial)
				pending.TurnID = turn.ID
				return call, revisionReply("awaiting_confirmation", quoteRevisionSaved, pending)
			}
			scope, limit := medicalScopeAnswer(turn.Transcript, pending.MedicalScope)
			if scope == "" || limit == "" {
				if scope != "" && scope != pending.MedicalScope {
					e.tools.quoteRevisionSerial++
					pending.ID = fmt.Sprintf("revision-%d", e.tools.quoteRevisionSerial)
					pending.MedicalScope = scope
					pending.TurnID = turn.ID
				}
				note := medicalScopeQuestion
				if pending.MedicalScope != "" {
					note = "已记下医保外范围：" + pending.MedicalScope + "。只询问所选医保外的保额档位，不计算。"
				}
				return call, revisionReply("needs_medical_selection", note, pending)
			}
			names := map[string]string{"三者": thirdPartyMedical, "司机": driverMedical, "乘客": passengerMedical}
			if scope == "司机乘客" {
				args.Config = pairedRiderConfig(limit)
			} else {
				args.Config = map[string]any{names[scope]: limit}
			}
			for name := range args.Config {
				if !slices.Contains(e.quoteSchema().Options[name], limit) {
					return call, revisionReply("unsupported_selection", "请按活动目录核对医保外可选档位。", pending)
				}
			}
			args.Configs, args.Action, args.ID = nil, "", ""
		}
	}
	if !e.validResolvedQuoteRequests(args.Resolved) || len(args.Resolved) > 0 && args.Action != "cancel" && (args.Action != "" || len(args.Config)+len(args.Configs) == 0) {
		return call, revisionReply("invalid", "resolved_request_ids 必须对应尚未处理的要求，并与 config 或 configs 更新一起提交。", e.tools.quoteRevision)
	}
	if args.Action == "cancel" && args.ID == "" && e.tools.quoteRevision == nil && len(args.Resolved) > 0 && len(args.Config)+len(args.Configs) == 0 {
		e.reconcileQuoteRequests(turn, args.Resolved)
		return call, revisionReply("cancelled", "已撤销指定的未登记要求，保留原已确认方案。", nil)
	}
	if args.Action != "" || args.ID != "" {
		return e.resolveQuoteRevision(turn, call, args.Action, args.ID, len(args.Config) > 0 || len(args.Configs) > 0)
	}
	if note := e.unsupportedRevisionTier(args.Config, args.Configs); note != "" {
		return call, revisionReply("unsupported_selection", note, e.tools.quoteRevision)
	}

	if note := e.medicalLimitClarification(turn, args.Resolved, args.Config, args.Configs); note != "" {
		return call, revisionReply("unresolved_changes", note, e.tools.quoteRevision)
	}
	if !e.resolutionIncludesRequestedCoverages(turn, args.Resolved, args.Config, args.Configs) {
		return call, revisionReply("unresolved_changes", "本次 config/configs 未包含所处理要求的全部 required_coverages。请登记对应保障的实际变化，不得只修改主险后将附加险要求标为已处理。", e.tools.quoteRevision)
	}
	if !e.hasQuotedSelection() {
		return call, ""
	}
	pending := e.tools.quoteRevision
	if len(args.Configs) > 0 {
		if len(args.Config) > 0 {
			return call, revisionReply("invalid", "比较请把全部改动放进各个 configs，不要同时传 config。", pending)
		}
		for i, variant := range args.Configs {
			if !validRevisionConfig(variant) {
				return call, revisionReply("invalid", "每个比较方案必须包含明确的布尔值或档位字符串。", pending)
			}
			// Carry a previously staged selection into every hypothetical option.
			merged := map[string]any{}
			if pending != nil {
				for key, value := range pending.Config {
					merged[key] = value
				}
			}
			for key, value := range variant {
				merged[key] = value
			}
			args.Configs[i] = merged
		}
		memory, _ := e.memorySnapshot()
		reply := e.stageQuoteRequest(turn, nil, args.Configs, memory)
		e.reconcileQuoteRequests(turn, args.Resolved)
		return call, reply
	}
	if len(args.Config) == 0 {
		if len(e.tools.unresolvedQuoteRequests) > 0 {
			return call, revisionReply("unresolved_changes", "请先登记被打断后尚未处理的保障要求，再确认完整报价范围。", pending)
		}
		if pending != nil {
			return call, revisionReply("awaiting_confirmation", quoteRevisionSaved, pending)
		}
		return call, ""
	}
	if !validRevisionConfig(args.Config) {
		return call, revisionReply("invalid", "保障选项必须是布尔值或档位字符串。", pending)
	}
	memory, _ := e.memorySnapshot()
	changes := map[string]any{}
	if pending != nil {
		for key, value := range pending.Config {
			changes[key] = value
		}
	}
	for key, value := range args.Config {
		changes[key] = value
	}
	var state struct {
		Quote map[string]any `json:"quote"`
	}
	_ = json.Unmarshal(memory, &state)
	unchanged := len(state.Quote) > 0
	for key, value := range changes {
		if !reflect.DeepEqual(value, state.Quote[key]) {
			unchanged = false
		}
	}
	if unchanged && !openMedical && (pending == nil || !pending.NeedsMedical) {
		e.reconcileQuoteRequests(turn, args.Resolved)
		if len(e.tools.unresolvedQuoteRequests) > 0 {
			return call, revisionReply("unresolved_changes", "当前参数没有处理全部被打断的要求，请继续核对完整范围。", pending)
		}
		if pending == nil && choice == nil && len(args.Resolved) == 0 && !e.addingHolidayRider(turn.Transcript) {
			return call, ""
		}
		e.tools.quoteRevision = nil
		return call, revisionReply("unchanged", "调整后的保障与当前已确认方案相同，使用现有有效报价；不要再说正在计算。", nil)
	}
	reply := e.stageQuoteRequest(turn, changes, nil, memory)
	if choice != nil && pending == nil {
		e.tools.quoteRevision.comparisonSource = e.tools.lastResult
	}
	e.tools.quoteRevision.NeedsMedical = openMedical
	e.tools.quoteRevision.MedicalScope = ""
	if openMedical {
		reply = revisionReply("needs_medical_selection", medicalScopeQuestion, e.tools.quoteRevision)
	} else if choice != nil && comparisonNameQuestion.MatchString(strings.TrimSpace(turn.Transcript)) {
		// The follow-up runs in a fresh model turn. Carry the question through
		// the validated receipt without hardcoding a persona or a spoken name.
		reply = revisionReply("awaiting_confirmation", "来电人还问了你的名字。先按当前身份简短回答如何称呼你，已经回答过就不重复。"+quoteRevisionSaved, e.tools.quoteRevision)
	}
	e.reconcileQuoteRequests(turn, args.Resolved)
	return call, reply
}

func validRevisionConfig(config map[string]any) bool {
	if len(config) == 0 {
		return false
	}
	for _, value := range config {
		switch value.(type) {
		case bool, string:
		default:
			return false
		}
	}
	return true
}

func (e *Engine) stageQuoteRequest(turn *Turn, config map[string]any, configs []map[string]any, memory json.RawMessage) string {
	pending := e.tools.quoteRevision
	if pending != nil && reflect.DeepEqual(config, pending.Config) && reflect.DeepEqual(configs, pending.Configs) && e.quoteRevisionCurrent(pending, memory) {
		return revisionReply("awaiting_confirmation", quoteRevisionSaved, pending)
	}
	resume := e.revisionNeedsBreakdown(pending, turn, memory)
	e.tools.quoteRevisionSerial++
	pending = &pendingQuoteRevision{ID: fmt.Sprintf("revision-%d", e.tools.quoteRevisionSerial), Config: config, Configs: configs, Memory: append(json.RawMessage(nil), memory...), PlanVersion: e.quotePlanVersion("quote_total"), TurnID: turn.ID}
	if len(config) > 0 {
		var base struct {
			Quote map[string]any `json:"quote"`
		}
		_ = json.Unmarshal(memory, &base)
		if base.Quote == nil {
			base.Quote = make(map[string]any)
		}
		e.quoteSchema().Normalize(base.Quote)
		for coverage, option := range config {
			base.Quote[coverage] = option
		}
		pending.Selection = base.Quote
	}
	pending.ResumeBreakdown = resume && len(configs) == 0
	e.tools.quoteRevision = pending
	if delivery := e.currentQuoteDelivery(); delivery != nil && delivery.status != "cancelled" && delivery.status != "superseded" {
		delivery.status = "paused"
		delivery.epoch++
		e.traceQuoteDelivery(delivery, turn.ID, "revision_pending")
	}
	e.log.Info("quote: revision awaiting confirmation", "revision", pending.ID, "turn", turn.ID, "coverages", len(config), "variants", len(configs))
	return revisionReply("awaiting_confirmation", quoteRevisionSaved, pending)
}

func (e *Engine) quoteRevisionCurrent(pending *pendingQuoteRevision, memory json.RawMessage) bool {
	task := &tools.Task{Tool: tools.Tool{Name: "quote_total"}, Request: tools.Request{Memory: pending.Memory}}
	return pending.PlanVersion == e.quotePlanVersion("quote_total") && quoteInputsUnchanged(task, memory)
}

func (e *Engine) resolveQuoteRevision(turn *Turn, call provider.ToolCall, action, id string, hasChanges bool) (provider.ToolCall, string) {
	pending := e.tools.quoteRevision
	if (action != "confirm" && action != "cancel") || id == "" || hasChanges {
		return call, revisionReply("invalid", "确认或取消只能传当前 revision_id 和 revision_action；新的选定方案用 config，比较用完整 configs 重新登记。", pending)
	}
	if id == e.tools.confirmedRevision && pending == nil {
		return call, revisionReply("already_confirmed", "该调整已提交，不要重复计算。等待其结果或回答新的问题。", nil)
	}
	if pending == nil || pending.ID != id {
		return call, revisionReply("expired", "该确认已失效。请依据当前待确认改动再次与客户确认。", pending)
	}
	if action == "cancel" {
		turn.quoteRevisionHandled = true
		e.tools.quoteRevision = nil
		e.tools.unresolvedQuoteRequests = nil
		e.log.Info("quote: revision cancelled", "revision", id, "turn", turn.ID)
		return call, revisionReply("cancelled", "已取消待确认改动，保留原已确认方案。按上下文简短回应。", nil)
	}
	if len(e.tools.unresolvedQuoteRequests) > 0 {
		return call, revisionReply("unresolved_changes", "先处理被打断后尚未登记的要求。用 config/configs 和 resolved_request_ids 更新完整范围，再请您确认。", pending)
	}
	if turn.ID == pending.TurnID || turn.Transcript == "" {
		return call, revisionReply("awaiting_confirmation", "必须等待客户后续发言确认，当前不能提交计算。", pending)
	}
	memory, _ := e.memorySnapshot()
	if !e.quoteRevisionCurrent(pending, memory) {
		return call, revisionReply("expired", "报价依据已经改变。保留的待确认改动在 pending_revision 中，请按 config 或 configs 重新登记并确认。", pending)
	}
	args := map[string]any{"config": pending.Selection}
	if len(pending.Configs) > 0 {
		args = map[string]any{"configs": pending.Configs}
	}
	raw, _ := json.Marshal(args)
	call.Arguments = string(raw)
	e.tools.quoteRevision = nil
	e.tools.confirmedRevision = id
	// A previous topic (e.g. a default quote) may have displaced an old
	// comparison. A newly confirmed comparison starts a new context even
	// when ASR split the coverage name and the limits across turns. Reset
	// here, before pricing, so a later topic change still wins. The result
	// and caller's final choice must still pass comparedLiabilityOption.
	if e.requestedLiability.displaced {
		options := e.liabilityOptions()
		if liabilityOnlyComparison(pending.Configs, options) || (len(pending.Configs) == 1 && !e.tools.quoteBaseDefault && comparedLiabilityBase(pending.Configs, memory, options) != nil) {
			e.requestedLiability.displaced = false
		}
	}
	e.log.Info("quote: revision confirmed", "revision", id, "turn", turn.ID, "coverages", len(pending.Config), "variants", len(pending.Configs))
	return call, ""
}

// A question about audio quality or a different proposed limit does not
// discharge the pending revision. Compare the spoken scope before skipping.
var adjustCoverageQuestion = regexp.MustCompile(`(?:还(?:有|要|需要|想|用)|其他|别的|另外).*(?:改|调整|加|变动|补充)|(?:这样|这样就|这么|这份方案)?(?:可以吗|对吗|确认吗|行吗|是吗|没问题吧)$`)
var spokenChoiceAmount = regexp.MustCompile(`([0-9一二两三四五六七八九十百千]+万)`)

func confirmsSpokenScope(text string, pending *pendingQuoteRevision) bool {
	if !strings.HasSuffix(text, "？") && !strings.HasSuffix(text, "?") {
		return false
	}
	normalized := NormalizePhrase(text)
	if !adjustCoverageQuestion.MatchString(normalized) {
		return false
	}
	// A named liability limit must match every tier under discussion. The
	// amount in a product description alone is not an acknowledgment.
	var limits []string
	for _, config := range append([]map[string]any{pending.Config}, pending.Configs...) {
		if limit, ok := config["三者险"].(string); ok {
			limits = append(limits, limit)
		}
	}
	if len(limits) == 0 {
		return true
	}
	if !strings.Contains(normalized, "三者") {
		return false
	}
	for _, m := range spokenChoiceAmount.FindAllString(normalized, -1) {
		limit := canonicalLiabilityAmount(m)
		if i := slices.Index(limits, limit); i >= 0 {
			limits = slices.Delete(limits, i, i+1)
		}
	}
	return len(limits) == 0
}

// A complete confirmation question can stream before the state-only tool call.
// Record the tool response normally, then avoid generating the same question
// a second time. Interrupted or unrelated replies still take the normal path.
func (e *Engine) quoteConfirmationAnswered(p *pendingResponse) bool {
	if !e.confirmsQuoteRevisions() || p.turn == nil || len(p.calls) != 1 || p.calls[0].Name != "quote_total" {
		return false
	}
	pending := e.tools.quoteRevision
	if pending == nil || pending.TurnID != p.turn.ID {
		return false
	}
	var result struct {
		Status string `json:"status"`
	}
	if json.Unmarshal([]byte(p.outputs[p.calls[0].ID]), &result) != nil || result.Status != "awaiting_confirmation" {
		return false
	}
	p.turn.mu.Lock()
	played := p.turn.Spoken
	if played == "" {
		played = p.turn.Response
	}
	text := strings.TrimSpace(strings.TrimPrefix(played, p.turn.Opening+p.turn.Readout))
	p.turn.mu.Unlock()
	return p.turn.Timings().CompletedNaturally && confirmsSpokenScope(text, pending)
}

// Keep the current pricing state next to the older readout instructions. A
// retained quote is not evidence that a newly staged comparison is calculating.
func (e *Engine) quoteRevisionRecoveryNote(turn *Turn) string {
	if !e.confirmsQuoteRevisions() || e.tools.quoteRevision == nil {
		return ""
	}
	raw, _ := json.Marshal(e.tools.quoteRevision)
	if turn == nil || turn.Transcript == "" || turn.ID == e.tools.quoteRevision.TurnID {
		return "\n【当前后续报价仍待确认】" + string(raw) + "\n本次登记已完成，现在只能复述已登记范围并询问还有其他调整吗。必须等待下一次来电人发言，当前禁止再次登记或调用 confirm，也不能说正在计算。尚未登记的其他要求仍须先处理。"
	}
	return "\n【当前后续报价仍待确认】" + string(raw) + `
上方讲解进度和金额属于之前已完成的报价。当前 pending_revision 只是登记，尚未提交计算，不得说正在算或等待结果，也不能拿旧方案金额回答新方案。根据最近连续的来电人发言判断完整意思：确认可能分成“就这三档”“其他不动”“你算吧”几句。范围已明确且来电人同意计算时，立即调用 quote_total，revision_action=confirm，并传当前 revision_id，等工具返回 running 后再说明正在计算。只说“我等着”不能凭空建立确认；应核对前文是否已明确同意。若尚未确认，简短核对完整范围；还有尚未登记的要求时先合并登记。普通澄清可以解释旧报价，但不能把新方案说成已算好。`
}
