package duplex

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/chuanmingliu/golive/internal/tools"
)

func TestConfirmedComparisonReadout(t *testing.T) {
	e := quotedTierEngine()
	task := e.tools.lastResult
	before, version := e.memorySnapshot()
	if got := e.confirmedComparisonReadout(task, ""); !slices.Equal(got, []string{"三者险400万这档总保费是1599元，比200万那档多199.3元。"}) {
		t.Fatalf("single alternative repeated the base or changed its price: %q", got)
	}
	task.Result.Output = []byte(strings.ReplaceAll(tierReceipt, "1599", "1299.6"))
	if got := e.confirmedComparisonReadout(task, ""); !slices.Equal(got, []string{"三者险400万这档总保费是1299.6元，比200万那档少100.1元。"}) {
		t.Fatalf("lower premium: %q", got)
	}
	after, v := e.memorySnapshot()
	if string(after) != string(before) || v != version {
		t.Fatal("comparison selected a tier")
	}
}

func TestConfirmedComparisonReadoutRequestedTiers(t *testing.T) {
	e := quotedTierEngine()
	task := e.tools.lastResult
	const base = `{"status":"quote","currency":"CNY","compare":true,"total":10316,"selection":{"三者险":"200万","车损险":true},"lines":[{"coverage":"三者险","choice":"200万","premium":1305},{"coverage":"车损险","premium":9011}],"variants":[`
	const same = `{"same":true,"change":{"三者险":"200万"},"selection":{"三者险":"200万","车损险":true},"total":10316,"lines":[{"coverage":"三者险","choice":"200万","premium":1305},{"coverage":"车损险","premium":9011}]}`
	const others = `{"change":{"三者险":"300万"},"selection":{"三者险":"300万","车损险":true},"total":10541,"lines":[{"coverage":"三者险","choice":"300万","premium":1530},{"coverage":"车损险","premium":9011}]},
        {"change":{"三者险":"400万"},"selection":{"三者险":"400万","车损险":true},"total":10721,"lines":[{"coverage":"三者险","choice":"400万","premium":1710},{"coverage":"车损险","premium":9011}]}]}`
	task.Request.Arguments = []byte(`{"configs":[{"三者险":"300万"},{"三者险":"400万"}]}`)
	task.Result.Output = []byte(base + others)
	want := []string{"三者险300万总价10541元。", "三者险400万总价10721元。"}
	if got := e.confirmedComparisonReadout(task, ""); !slices.Equal(got, want) {
		t.Fatalf("two explicit tiers: %q", got)
	}
	const includeBase = "没有其他调整，就这三个保额比一下。"
	three := append([]string{"三者险200万总价10316元。"}, want...)
	if got := e.confirmedComparisonReadout(task, includeBase); !slices.Equal(got, three) {
		t.Fatalf("counted current tier and two alternatives: %q", got)
	}
	if got := e.confirmedComparisonReadout(task, "这两档比一下。"); !slices.Equal(got, want) {
		t.Fatalf("requested alternatives only: %q", got)
	}
	if got := e.confirmedComparisonReadout(task, "这四档比一下。"); got != nil {
		t.Fatalf("mismatched count: %q", got)
	}
	task.Request.Arguments = []byte(`{"configs":[{"三者险":"200万"},{"三者险":"300万"},{"三者险":"400万"}]}`)
	task.Result.Output = []byte(base + same + "," + others)
	if got := e.confirmedComparisonReadout(task, includeBase); !slices.Equal(got, three) {
		t.Fatalf("three tiers including current: %q", got)
	}
	for _, broken := range []string{
		strings.Replace(same, "10316", "10317", 1),
		strings.Replace(same, "1305", "1405", 1),
		strings.Replace(same, "true", "false", 1),
	} {
		task.Result.Output = []byte(base + broken + "," + others)
		if got := e.confirmedComparisonReadout(task, ""); got != nil {
			t.Fatalf("conflicting current variant: %q", got)
		}
	}
}

func TestConfirmedComparisonReadoutRejectsUnverified(t *testing.T) {
	e := quotedTierEngine()
	task := e.tools.lastResult
	for _, bad := range [][2]string{
		{"CNY", "USD"}, {`"compare":true`, `"compare":false`},
		{"1599", "null"}, {"1599", "-1"}, {"1399.7", "null"},
		{`"change":`, `"error":"failed","change":`},
		{`"change":`, `"skipped":["车损险"],"change":`},
		{`"change":`, `"same":true,"change":`},
		{`"change":{"三者险":"400万"}`, `"change":{"三者险":"300万"}`},
		{`"400万","车损险":true`, `"400万","车损险":false`},
		{`"choice":"400万"`, `"choice":"300万"`},
		{`"premium":354.3`, `"premium":null`},
	} {
		raw := strings.Replace(tierReceipt, bad[0], bad[1], 1)
		if raw == tierReceipt || !json.Valid([]byte(raw)) {
			t.Fatal(bad)
		}
		task.Result.Output = []byte(raw)
		if got := e.confirmedComparisonReadout(task, ""); got != nil {
			t.Errorf("issued %q for %v", got, bad)
		}
	}
	task.Result.Output = []byte(tierReceipt)
	for _, arg := range []string{`{}`, `{"config":{"三者险":"400万"}}`, `{"configs":[{"三者险":"400万"},{"三者险":"300万"}]}`, `{"configs":[{"三者险":"400万","车损险":false}]}`} {
		task.Request.Arguments = []byte(arg)
		if got := e.confirmedComparisonReadout(task, ""); got != nil {
			t.Errorf("%s gave %q", arg, got)
		}
	}
	for _, modify := range []func(*tools.Task){
		func(t *tools.Task) { t.Cancel() },
		func(t *tools.Task) { t.Tool.Name = "other" },
		func(t *tools.Task) { t.Result.Err = errors.New("timeout") },
		func(t *tools.Task) { t.Request.Memory = []byte(`{"quote":{"三者险":"300万","车损险":true}}`) },
	} {
		task := quotedTierEngine().tools.lastResult
		modify(task)
		if got := e.confirmedComparisonReadout(task, ""); got != nil {
			t.Errorf("unsafe receipt %q", got)
		}
	}
}

func TestConfirmedComparisonFullUnchangedInput(t *testing.T) {
	e := quotedTierEngine()
	task := e.tools.lastResult
	const option = `{"三者险":"400万","车损险":true}`
	task.Request.Arguments = []byte(`{"configs":[` + option + `]}`)
	task.Result.Output = []byte(strings.Replace(tierReceipt, `"change":{"三者险":"400万"}`, `"change":`+option, 1))
	if got := e.confirmedComparisonReadout(task, ""); len(got) != 1 || !strings.Contains(got[0], "1599元") {
		t.Fatalf("valid full selection: %v", got)
	}
	task.Request.Arguments = []byte(strings.ReplaceAll(string(task.Request.Arguments), "true", "false"))
	task.Result.Output = []byte(strings.ReplaceAll(string(task.Result.Output), option, strings.ReplaceAll(option, "true", "false")))
	if got := e.confirmedComparisonReadout(task, ""); len(got) != 0 {
		t.Fatalf("changed a second product: %v", got)
	}
}
