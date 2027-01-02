package duplex

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/chuanmingliu/golive/internal/tools"
)

// The motor calculator's displayed line names and the plan's selection
// keys differ. Keep this fixture in the shape returned by the service.
const motorCurrentPrice = `{"status":"quote","currency":"CNY","total":10541,"selection":{"三者险":"300万","司机责任险":"2万","乘客责任险":"2万","车损险":true,"交强险":true,"车船税":"代缴"},"lines":[{"coverage":"三者险","choice":"300万","premium":1530},{"coverage":"乘客险","choice":"2万","premium":64.8},{"coverage":"司机险","choice":"2万","premium":16.2},{"coverage":"车损险","choice":"70万","premium":7560},{"coverage":"交强险","premium":950},{"coverage":"车船税","premium":420}]}`

func motorAliases(e *Engine) {
	b := e.tools.quoteBrief
	schema := b.Plans[b.Plan]
	schema.Aliases = map[string]string{"司机险": "司机责任险", "乘客险": "乘客责任险"}
	b.Plans[b.Plan] = schema
}

func TestCurrentPriceCatalogAliases(t *testing.T) {
	for _, tc := range []struct {
		from, to string
		valid    bool
	}{
		{"", "", true},
		{"司机险", "司机责任险", true},
		{"司机险", "乘客责任险", false},
		{"司机险", "未定义司机险", false},
		{"代缴", "不代缴", false},
		{`"车船税":"代缴"`, `"车船税":false`, false},
		{`"choice":"300万"`, `"choice":"400万"`, false},
		{`"choice":"2万"`, `"choice":"5万"`, false},
	} {
		data := strings.Replace(motorCurrentPrice, tc.from, tc.to, 1)
		e, turn := freshPriceTurn(t, "改完总价多少？", data)
		motorAliases(e)
		turn.quoteDelivery.task.Request.Arguments = json.RawMessage(`{"config":{"三者险":"300万"}}`)
		if e.prepareCurrentPrice(turn) != tc.valid {
			t.Errorf("%q -> %q, expected %v", tc.from, tc.to, tc.valid)
		}
	}
}

func TestConfirmedComparisonCatalogAliases(t *testing.T) {
	e := quotedTierEngine()
	motorAliases(e)
	task := e.tools.lastResult
	var q map[string]any
	if err := json.Unmarshal([]byte(motorCurrentPrice), &q); err != nil {
		t.Fatal(err)
	}
	memory, _ := json.Marshal(map[string]any{"quote": q["selection"]})
	task.Request = tools.Request{Memory: memory, Arguments: json.RawMessage(`{"configs":[{"三者险":"400万"}]}`)}
	alt := strings.NewReplacer("300万", "400万", "10541", "10721", "1530", "1710").Replace(motorCurrentPrice)
	var variant map[string]any
	if err := json.Unmarshal([]byte(alt), &variant); err != nil {
		t.Fatal(err)
	}
	variant["change"] = map[string]any{"三者险": "400万"}
	q["compare"] = true
	q["variants"] = []any{variant}
	task.Result.Output, _ = json.Marshal(q)
	parts := e.confirmedComparisonReadout(task, "就这个。")
	if len(parts) != 1 || !strings.Contains(parts[0], "10721元") || strings.Contains(parts[0], "10541元") {
		t.Fatal(parts)
	}
}
