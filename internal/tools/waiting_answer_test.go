package tools

import (
	"strings"
	"testing"
)

func TestWaitingAnswerToolDefinition(t *testing.T) {
	for _, tool := range []Tool{{Name: "quote", Async: true}, {Name: "lookup", Parameters: []byte(`{"type":"object"}`)}, {Name: "memory", Builtin: "update_memory"}} {
		if strings.Contains(string(tool.Definition()), WaitingAnswerField) != (tool.Builtin == "") {
			t.Fatal(string(tool.Definition()))
		}
	}
	for _, tc := range []struct{ args, want, answer string }{
		{`{"q":2,"_golive_waiting_answer":"  The lid seals the top. "}`, `{"q":2}`, "The lid seals the top."},
		{`{"_golive_waiting_answer":42}`, `{}`, ""},
		{`{ "q":3 }`, `{ "q":3 }`, ""},
	} {
		a, b := TakeWaitingAnswer(tc.args)
		if a != tc.want || b != tc.answer {
			t.Fatalf("%q %q", a, b)
		}
	}
}
