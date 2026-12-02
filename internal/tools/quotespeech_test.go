package tools

import (
	"strings"
	"testing"
)

func TestTheDefaultQuoteSpeechReadsAQuoteOut(t *testing.T) {
	qs, err := ParseQuoteSpeech([]byte(DefaultQuoteSpeech))
	if err != nil {
		t.Fatal(err)
	}
	out := qs.Readout([]byte(`{"status":"quote","total":3135,"currency":"CNY","lines":[{"coverage":"交强险","premium":950},{"coverage":"三者险","choice":"200万","premium":1185},{"coverage":"车损险","premium":1000}],"skipped":["医保外用药责任险"]}`))
	want := "交强险950元，三者险200万1185元，车损险1000元，合计3135元。医保外用药责任险暂时算不了。"
	if out != want {
		t.Fatalf("readout %q\nwant    %q", out, want)
	}
	// The lead service's quote carries no status field: total and lines say
	// what it is (the 17:30 call of 10-24 said nothing for want of this).
	if out := qs.Readout([]byte(`{"total":11404.75,"currency":"CNY","lines":[{"coverage":"交强险","premium":950}],"skipped":["玻璃险"]}`)); !strings.Contains(out, "合计11405元") || !strings.Contains(out, "玻璃险暂时算不了") {
		t.Fatalf("a status-less quote was not read out: %q", out)
	}
	if qs.Readout([]byte(`{"status":"need","missing":[]}`)) != "" {
		t.Fatal("a need was read out as a quote")
	}
	if _, err := ParseQuoteSpeech([]byte(`{"prehook":"x","template":"{{ total | nosuchfilter }}"}`)); err == nil || !strings.Contains(err.Error(), "template") {
		t.Fatalf("a bad template was accepted: %v", err)
	}
}

// A result that compares options is read from the compare template:
// organized around what changes and by how much, not the plan's lines
// read three times.
func TestAComparisonIsReadAsDifferences(t *testing.T) {
	qs, err := ParseQuoteSpeech([]byte(DefaultQuoteSpeech))
	if err != nil {
		t.Fatal(err)
	}
	out := []byte(`{"status":"quote","compare":true,"total":10299.8,"lines":[{"coverage":"交强险","premium":950}],"variants":[
	  {"label":"三者险200万","total":10299.8,"diff":0,"diff_abs":0,"same":true},
	  {"label":"三者险300万","total":10524.8,"diff":225,"diff_abs":225,"more":true},
	  {"label":"不要座位险","total":10235,"diff":-64.8,"diff_abs":64.8,"more":false},
	  {"label":"划痕险9999","error":"x"}]}`)
	got := qs.Readout(out)
	want := "现在这个方案一共10300元。三者险200万就是现在的方案；三者险300万一共10525元，多225元；不要座位险一共10235元，少65元；划痕险9999暂时算不了；"
	if got != want {
		t.Fatalf("readout:\n%s\nwant:\n%s", got, want)
	}
	// The owner's own compare template, and a broken one refused.
	own, err := ParseQuoteSpeech([]byte(`{"posthook":"算好了，","posthook_status":"quote","compare_template":"{% for v in variants %}{{ v.label }}{% if not v.error %}{{ v.total | round | int }}{% endif %}{% endfor %}"}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := own.Readout(out); got != "三者险200万10300三者险300万10525不要座位险10235划痕险9999" {
		t.Fatalf("own template: %q", got)
	}
	if _, err := ParseQuoteSpeech([]byte(`{"posthook":"算好了，","compare_template":"{% for v in variants %}"}`)); err == nil {
		t.Fatal("a broken compare template was accepted")
	}
}

func TestComparisonReadsChangedPremiumsWithoutInventingMissingLines(t *testing.T) {
	qs, err := ParseQuoteSpeech([]byte(DefaultQuoteSpeech))
	if err != nil {
		t.Fatal(err)
	}
	out := qs.Readout([]byte(`{"status":"quote","compare":true,"total":1200,"variants":[
 {"label":"三者险200万","same":true,"total":1200,"change":{"三者险":"200万"},"lines":[{"coverage":"三者险","premium":200},{"coverage":"车损险","premium":1000}]},
 {"label":"三者险300万","total":1300,"diff_abs":100,"more":true,"change":{"三者险":"300万"},"lines":[{"coverage":"三者险","premium":300},{"coverage":"车损险","premium":1000}]},
 {"label":"三者险400万","total":1400,"diff_abs":200,"more":true,"change":{"三者险":"400万"},"lines":[{"coverage":"三者险"}]},
 {"label":"附加险","total":1200,"diff_abs":0,"change":{"附加险":true},"lines":[{"coverage":"附加险","premium":0}]},
 {"label":"未报价项","total":1200,"diff_abs":0,"skipped":["未报价项"],"change":{"未报价项":true},"lines":[{"coverage":"未报价项","premium":0}]},
 {"label":"重复项","total":1200,"diff_abs":0,"change":{"重复项":true},"lines":[{"coverage":"重复项","premium":7},{"coverage":"重复项","premium":7}]},
 {"label":"失败项","error":"unavailable","change":{"失败项":true},"lines":[{"coverage":"失败项","premium":99}]}]}`))
	for _, want := range []string{"三者险保费200元", "三者险保费300元", "三者险单项保费未返回", "附加险保费0元", "一共1300元"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %s: %s", want, out)
		}
	}
	for _, bad := range []string{"车损险保费", "失败项保费99元", "三者险保费100元", "未报价项保费0元", "重复项保费7元"} {
		if strings.Contains(out, bad) {
			t.Fatalf("invented/unrequested %s: %s", bad, out)
		}
	}
}

func TestDriverComparisonUsesPremiumFromCatalogAlias(t *testing.T) {
	qs, err := ParseQuoteSpeech([]byte(DefaultQuoteSpeech))
	if err != nil {
		t.Fatal(err)
	}
	got := qs.Readout([]byte(`{"status":"quote","compare":true,"total":10316,"variants":[
 {"label":"司机责任险10万","total":10380.8,"more":true,"diff_abs":64.8,"change":{"司机责任险":"10万"},"lines":[{"coverage":"司机险","premium":81}]},
 {"label":"司机责任险20万","total":10461.8,"more":true,"diff_abs":145.8,"change":{"司机责任险":"20万"},"lines":[{"coverage":"司机险","premium":162}]}]}`))
	if !strings.Contains(got, "司机责任险保费81元") || !strings.Contains(got, "司机责任险保费162元") || strings.Contains(got, "未返回") {
		t.Fatal(got)
	}
	t.Log(got)
}
