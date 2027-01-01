package duplex

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/chuanmingliu/golive/internal/tools"
)

func TestBridgeComparisonIncludesOnlyUnheardBase(t *testing.T) {
	for _, heard := range []bool{false, true} {
		e := quotedTierEngine()
		task := e.tools.lastResult
		var q map[string]any
		if err := json.Unmarshal(task.Result.Output, &q); err != nil {
			t.Fatal(err)
		}
		orig := append(json.RawMessage(nil), task.Result.Output...)
		prior := map[string]any{"same": true, "change": q["selection"], "selection": q["selection"], "total": q["total"], "lines": q["lines"]}
		q["variants"] = append([]any{prior}, q["variants"].([]any)...)
		task.Result.Output, _ = json.Marshal(q)
		d := e.tools.quoteDelivery
		e.tools.quoteDelivery = &quoteDelivery{task: &tools.Task{Result: tools.Result{Output: orig}}, total: quoteTotalPlayback{amount: "1399.7", pending: !heard}}
		if heard {
			e.tools.quoteDelivery.total.heardBy = "prior"
		}
		got := strings.Join(e.confirmedComparisonReadout(task, "就这个。"), "")
		if strings.Contains(got, "1399.7元") == heard || strings.Count(got, "1599元") != 1 {
			t.Fatalf("heard %v: %q", heard, got)
		}
		e.tools.quoteDelivery = d
		if reply := e.verifiedComparedTier("400万"); reply == nil || *reply != 1599 {
			t.Fatal("alternative unavailable")
		}
		if reply := e.verifiedComparedTier("200万"); reply == nil || *reply != 1399.7 {
			t.Fatal("base unavailable")
		}
		for key, val := range map[string]any{"total": 1234, "lines": []any{}, "same": false, "change": map[string]any{"三者险": "300万"}, "selection": map[string]any{}, "skipped": []string{"车损险"}, "error": "partial"} {
			saved := prior[key]
			prior[key] = val
			task.Result.Output, _ = json.Marshal(q)
			if got := e.confirmedComparisonReadout(task, ""); got != nil || e.verifiedComparedTier("400万") != nil {
				t.Fatalf("accepted corrupt %s: %v", key, got)
			}
			prior[key] = saved
		}
	}
}
