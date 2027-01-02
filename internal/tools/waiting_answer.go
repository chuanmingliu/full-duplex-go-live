package tools

import (
	"encoding/json"
	"strings"
)

// This optional, model-facing field carries speech, never executor arguments.
const WaitingAnswerField = "_golive_waiting_answer"

func waitingAnswerSchema(params json.RawMessage) json.RawMessage {
	var schema map[string]any
	if json.Unmarshal(params, &schema) != nil || schema["type"] != "object" {
		return params
	}
	props, ok := schema["properties"].(map[string]any)
	if schema["properties"] == nil {
		props = map[string]any{}
		schema["properties"] = props
	} else if !ok {
		return params
	}
	props[WaitingAnswerField] = map[string]any{"type": "string", "description": "如果还有被打断的要点或未回答的问题，且无需本次工具结果就能回答，把对用户说的简短答案放在这里。仅一个调用填写；没有就省略。不要重复已说内容，不要猜测结果，不要填等待提示。"}
	b, _ := json.Marshal(schema)
	return b
}

func TakeWaitingAnswer(args string) (string, string) {
	var obj map[string]json.RawMessage
	if json.Unmarshal([]byte(args), &obj) != nil {
		return args, ""
	}
	raw, ok := obj[WaitingAnswerField]
	if !ok {
		return args, ""
	}
	delete(obj, WaitingAnswerField)
	var answer string
	_ = json.Unmarshal(raw, &answer)
	b, _ := json.Marshal(obj)
	return string(b), strings.TrimSpace(answer)
}
