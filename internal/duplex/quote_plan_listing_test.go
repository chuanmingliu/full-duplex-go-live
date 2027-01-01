package duplex

import (
	"github.com/chuanmingliu/golive/internal/live"
	"strings"
	"testing"
)

func TestPlanListingReply(t *testing.T) {
	const output = `{"status":"quote","total":300,"currency":"CNY","selection":{"三者险":"200万"},"lines":[{"coverage":"三者险","choice":"200万","premium":300}]}`
	const ask = "那车身划痕呢？有吗？"
	for _, tc := range []struct{ name, input, want string }{
		{"absent", ask, "这份报价里没单独列出划痕险。"},
		{"present", "三者险有没有？", "有，这份报价里列了三者险。"},
		{"edit", "把划痕险加上，三者险有吗？", ""},
		{"unknown", "玻璃破碎险有吗？", ""},
		{"policy", "玻璃破碎在车损险里面有吗？", ""},
		{"multi", "三者险有吗？多少钱？", ""},
		{"ambiguous", ask, ""}, {"pending", ask, ""}, {"partial", ask, ""}, {"wrong plan", ask, ""}, {"replaced", ask, ""}, {"interrupted", ask, ""}, {"variants", ask, ""}, {"skipped", ask, ""}, {"no selection", ask, ""}, {"inconsistent", ask, ""}, {"comparison", ask, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := comparisonChoiceEngine()
			setUpRiderBase(e)
			ts := e.tools
			task := ts.lastResult
			task.ID = "plan"
			ts.quoteTaskID = task.ID
			task.Result.Output = []byte(output)
			task.Request.Arguments = []byte("{}")
			_, task.Request.MemoryVersion = e.memorySnapshot()
			schema := e.quoteSchema()
			schema.Options["划痕险"] = []string{"2000"}
			schema.Aliases = map[string]string{"车身划痕险": "划痕险"}
			ts.quoteBrief.Plans["motor"] = schema
			turn := &Turn{Transcript: tc.input}
			switch tc.name {
			case "ambiguous":
				schema.Aliases["车身划痕"] = "三者险"
			case "pending":
				ts.quoteRevision = &pendingQuoteRevision{}
			case "partial":
				ts.lastResultCut = true
			case "wrong plan":
				task.Request.QuotePlanVersion++
			case "replaced":
				ts.quoteRevisionSerial++
			case "interrupted":
				turn.interruption = &live.InterruptionContext{ItemID: "old"}
			case "variants":
				task.Result.Output = []byte(strings.Replace(output, "{", `{"variants":[{}],`, 1))
			case "skipped":
				task.Result.Output = []byte(strings.Replace(output, "{", `{"skipped":["划痕险"],`, 1))
			case "no selection":
				task.Result.Output = []byte(strings.Replace(output, "selection", "missing", 1))
			case "inconsistent":
				task.Result.Output = []byte(strings.Replace(output, `"selection":{`, `"selection":{"划痕险":"2000",`, 1))
			case "comparison":
				task.Request.Arguments = []byte(`{"configs":[{}]}`)
			}
			if got := e.directQuoteReply(turn); got != tc.want || turn.ackOnly || ts.async != 0 {
				t.Fatalf("reply %q want %q", got, tc.want)
			}
		})
	}
}
