package duplex

import (
	"github.com/chuanmingliu/golive/internal/tools"
	"testing"
)

func TestFirstDefaultQuoteWithSilentPosthook(t *testing.T) {
	qs, err := tools.ParseQuoteSpeech([]byte(`{"posthook_status": "quote", "template": "一共{% if total == total | int %}{{ total | int }}{% else %}{{ total }}{% endif %}元。{% if lines %}其中{% for l in lines %}{{ l.coverage }}{% if l.choice %}{{ l.choice }}{% endif %}保费{% if l.premium == l.premium | int %}{{ l.premium | int }}{% else %}{{ l.premium }}{% endif %}元{% if not loop.last %}，{% else %}。{% endif %}{% endfor %}{% endif %}{% if skipped %}{{ skipped | join(\"、\") }}暂时算不了。{% endif %}"}`))
	if err != nil {
		t.Fatal(err)
	}
	e := new(Engine)
	task := &tools.Task{}
	task.Tool = tools.Tool{Name: "quote_total"}.WithSpeech(qs)
	task.Result.Output = []byte(`{"status":"quote","default":true,"total":125.5,"lines":[{"coverage":"甲险","choice":"10万","premium":100},{"coverage":"乙险","choice":"2万","premium":25.5}]}`)
	delivery := taskDelivery{task: task}
	opening, spoken, _ := e.quoteResultPrefix(delivery, 0, false)
	if opening != "" || spoken != "一共125.5元。其中甲险10万保费100元，乙险2万保费25.5元。" {
		t.Fatalf("opening %q readout %q", opening, spoken)
	}
	if _, s, _ := e.quoteResultPrefix(delivery, 1, false); s != "" {
		t.Fatal("stale quote spoken")
	}
	task.Result.Output = []byte(`{"status":"quote","total":125.5}`)
	if _, s, _ := e.quoteResultPrefix(delivery, 0, false); s != "" {
		t.Fatal("changed non-default behavior")
	}
}
