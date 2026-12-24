package duplex

import (
	"encoding/json"

	"github.com/chuanmingliu/golive/internal/live"
)

const ProductPageOpenedEvent = "product_page.opened"

// IsProductStage recognizes the page tracking events supported by the default template.
func IsProductStage(name string) bool {
	switch name {
	case "VUB-WebViewExposured-confirm_information_and_quote",
		"VUB-WebCustom-confirm_information_and_quote",
		"VUB-WebViewExposured-login_view_quotation",
		"VUB-WebCustom-license_plate_number_input_next",
		"VUB-WebViewExposured-uploadCarLicence",
		"VUB-WebCustom-uploadCarLicence",
		"VUB-WebViewExposured-model_matching_matching_results",
		"VUB-WebCustom-model_matching_model_confirmation",
		"VUB-WebViewExposured-quotationing",
		"VUB-WebCustom-global_module_quote_success",
		"VUB-WebViewExposured-global_module_quotation_failed",
		"VUB-WebCustom-car_adjustment_scheme",
		"VUB-WebCustom-choose_non_car_plan",
		"VUB-WebCustom-car_immediate_insurance",
		"VUB-WebCustom-insured_vehicle_change_vehicle",
		"VUB-WebViewExposured-car_explanation_of_insurance",
		"VUB-WebViewExposured-car_bonus_service",
		"VUB-WebCustom-ctc_read_and_agree",
		"VUB-WebViewExposured-pt_verification_code_input",
		"VUB-WebCustom-pt_verification_code_input",
		"VUB-WebViewExposured-pvc_next",
		"VUB-WebCustom-ctc_confirm_consent",
		"VUB-WebCustom-soip_submit_signature":
		return true
	}
	return false
}

// ApplyBusinessEvent accepts a trusted, session-scoped backend notification.
// User transcripts and model tool calls cannot manufacture this state. Repeated
// addV delivery is idempotent for the lifetime of the session.
func (e *Engine) ApplyBusinessEvent(name string) bool {
	if IsProductStage(name) {
		e.post(func() { e.trackingStage = name; e.productPageOpened = true })
		return true
	}
	if name == ProductPageOpenedEvent {
		e.post(func() {
			if !e.productPageOpened {
				e.productPageOpened = true
				e.log.Info("business: tracking event applied", "name", name)
			}
		})
		return true
	}
	if name != "addV" || e.tools == nil || e.tools.memory == nil {
		return false
	}
	e.post(func() {
		if e.wechatAdded || e.tools == nil || e.tools.memory == nil {
			return
		}
		patch := json.RawMessage(`{"wechat":{"status":"added"}}`)
		version, err := e.tools.memory.Patch(patch)
		if err != nil {
			return
		}
		e.wechatAdded = true
		var resume *Turn
		// An authoritative completion can arrive after retrieval or during speech.
		// Replan only the active WeChat answer; native tool tasks keep their state.
		if turn := e.wechatTurn; turn != nil && e.tracker.IsCurrent(turn) && e.assistantHasFloor() {
			e.ensureUserRecorded(turn)
			e.cancelBackend()
			e.gen.Bump()
			e.abortSpeech()
			next := e.tracker.Begin("", false)
			next.skillScope = skillScope(turn)
			e.specTurn = nil
			e.commitTurn(next)
			resume = next
		}
		e.deps.Emit(live.MemoryEvent{Envelope: live.Envelope{Type: live.ExtMemory}, Version: version, Patch: patch})
		e.prepareEventResponse(name, resume)
	})
	return true
}

// protectBusinessState preserves the backend's completed state through model
// updates, including whole-object replacement and deletion attempts.
func (e *Engine) protectBusinessState(raw json.RawMessage) (json.RawMessage, bool) {
	var patch map[string]any
	if json.Unmarshal(raw, &patch) != nil || patch == nil {
		return raw, true
	}
	wechat, _ := patch["wechat"].(map[string]any)
	if !e.wechatAdded {
		if wechat["status"] == "added" {
			return nil, false
		}
		return raw, true
	}
	if _, changed := patch["wechat"]; !changed {
		return raw, true
	}
	if wechat == nil {
		wechat = map[string]any{}
	}
	wechat["status"] = "added"
	patch["wechat"] = wechat
	out, _ := json.Marshal(patch)
	return out, true
}
