package duplex

import (
	"errors"
	"testing"

	"github.com/chuanmingliu/golive/internal/tools"
)

func TestRecoverableQuoteTotal(t *testing.T) {
	for _, tc := range []struct{ output, want string }{
		{`{"status":"quote","selection":{"三者险":"300万"},"total":10541}`, "10541"},
		{`{"status":"quote","currency":"CNY","total":10541.50,"variants":[]}`, "10541.5"},
		{`{"status":"quote","total":0}`, "0"},
		{`{"status":"quote","total":10541,"variants":[{"total":12000}]}`, ""},
		{`{"status":"quote","total":10541,"skipped":["交强险"]}`, ""},
		{`{"status":"quote","total":10541,"currency":"USD"}`, ""},
		{`{"status":"quote","total":10541,"error":"expired"}`, ""},
		{`{"status":"error","total":10541}`, ""},
		{`{"status":"quote","total":null}`, ""},
		{`{"status":"quote","total":-100}`, ""},
		{`{"status":"quote","lines":[{"premium":10541}]}`, ""},
		{`{`, ""},
	} {
		task := &tools.Task{Tool: tools.Tool{Name: "quote_total"}, Result: tools.Result{Output: []byte(tc.output)}}
		if got := recoverableQuoteTotal(task); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.output, got, tc.want)
		}
	}
	task := &tools.Task{Tool: tools.Tool{Name: "quote_total"}, Result: tools.Result{Output: []byte(`{"status":"quote","total":10541}`), Err: errors.New("incomplete")}}
	if recoverableQuoteTotal(nil) != "" || recoverableQuoteTotal(task) != "" {
		t.Error("accepted missing or failed task")
	}
	task.Result.Err = nil
	task.Request.Arguments = []byte(`{"configs":[{"三者险":"300万"}]}`)
	if recoverableQuoteTotal(task) != "" {
		t.Error("accepted base price for comparison")
	}
	task.Request.Arguments = nil
	task.Cancel()
	if recoverableQuoteTotal(task) != "" {
		t.Error("accepted cancelled task")
	}
}

func TestContainsQuoteTotal(t *testing.T) {
	for _, tc := range []struct {
		played, amount string
		want           bool
	}{
		{"三者三", "10541", false},
		{"三者三百万的方案算好了，合计1054", "10541", false},
		{"三者三百万的方案算好了，合计10541元。", "10541", true},
		{"一共是 10,541。", "10541", true},
		{"一万零五百四十一块钱。", "10541", true},
		{"保费合计一万零五百四十一", "10541", true},
		{"这份保单是一万零五百四十一点五元。", "10541.5", true},
		{"两千零九十元", "2090", true},
		{"一万零一十元", "10010", true},
		{"一万零五百四十一元五角", "10541.5", true},
		{"一万零五百四十一元零五分", "10541.05", true},
		{"一万零五百四十一元五角六分", "10541.56", true},
		{"一万零五百四十一元的保额", "10541", false},
		{"总保费为１０５４１．５０元", "10541.5", true},
		{"总价10541.50元", "10541", false},
		{"报价出来了，一共11088块2。三者险300万。", "11088.2", true},
		{"总保费一万一千零八十八块二。", "11088.2", true},
		{"总保费11088块2。", "11088", false},
		{"总保费11088块2。", "11088.02", false},
		{"总保费11088块2分。", "11088.2", false},
		{"总保费11088块2万。", "11088.2", false},
		{"总保费11088块22。", "11088.2", false},
		{"保额11088块2。", "11088.2", false},
		{"总保费11088块", "11088.2", false},
		{"总保费11088块2", "11088.25", false},
		{"11088块2的保额。", "11088.2", false},
		{"合计10541点", "10541", false},
		{"一万零五百四十一元五角", "10541", false},
		{"三者险的保额是10541元。", "10541", false},
		{"保额为三百万元", "3000000", false},
		{"三百万元", "300", false},
		{"合计10541万元", "10541", false},
		{"总价110541元", "10541", false},
		{"一万一千零五百四十一元", "10541", false},
		{"总价105410元", "10541", false},
		{"10541", "10541", false},
		{"", "10541", false},
		{"10541元", "", false},
	} {
		if got := containsQuoteTotal(tc.played, tc.amount); got != tc.want {
			t.Errorf("containsQuoteTotal(%q, %q) = %t, want %t", tc.played, tc.amount, got, tc.want)
		}
	}
}
