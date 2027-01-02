package tools

import (
	"encoding/json"
	"fmt"
	"strings"
)

// CRMPromptPrefix carries the dial origin across the existing Active Call instructions field.
// The realtime adapter consumes it before constructing any model messages.
const CRMPromptPrefix = "[golive:prompt-source=crm:v1]\n"

const crmVarsPrefix = "[golive:prompt-source=crm:v2]\n"

func CRMInstructions(system string, vars map[string]any) (string, error) {
	business := UserBusinessVars(vars)
	if len(business) == 0 {
		return CRMPromptPrefix + system, nil
	}
	raw, err := json.Marshal(business)
	return crmVarsPrefix + string(raw) + "\n" + system, err
}

func ReadCRMInstructions(wire string) (string, bool, map[string]any, error) {
	if rest, ok := strings.CutPrefix(wire, crmVarsPrefix); ok {
		raw, system, found := strings.Cut(rest, "\n")
		var vars map[string]any
		if !found || json.Unmarshal([]byte(raw), &vars) != nil {
			return "", false, nil, fmt.Errorf("invalid CRM prompt variables")
		}
		return system, true, UserBusinessVars(vars), nil
	}
	system, ok := strings.CutPrefix(wire, CRMPromptPrefix)
	return system, ok, nil, nil
}
