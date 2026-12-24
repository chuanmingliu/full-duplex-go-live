package duplex

import (
	"strings"
	"testing"

	"github.com/chuanmingliu/golive/internal/config"
	"github.com/chuanmingliu/golive/internal/segment"
	"github.com/chuanmingliu/golive/internal/tools"
)

func defaultReadoutTask(t *testing.T) *tools.Task {
	t.Helper()
	qs, err := tools.ParseQuoteSpeech([]byte(`{"posthook_status": "quote", "template": "一共{% if total == total | int %}{{ total | int }}{% else %}{{ total }}{% endif %}元。{% if lines %}其中{% for l in lines %}{{ l.coverage }}{% if l.choice %}{{ l.choice }}{% endif %}保费{% if l.premium == l.premium | int %}{{ l.premium | int }}{% else %}{{ l.premium }}{% endif %}元{% if not loop.last %}，{% else %}。{% endif %}{% endfor %}{% endif %}{% if skipped %}{{ skipped | join(\"、\") }}暂时算不了。{% endif %}"}`))
	if err != nil {
		t.Fatal(err)
	}
	task := &tools.Task{}
	task.Tool = tools.Tool{Name: "quote_total"}.WithSpeech(qs)
	return task
}

func TestFirstDefaultQuoteWithSilentPosthook(t *testing.T) {
	e := new(Engine)
	task := defaultReadoutTask(t)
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

func TestDefaultQuoteGroupsSpeechAndTracksPartialDelivery(t *testing.T) {
	task := defaultReadoutTask(t)
	task.ID = "initial"
	task.Result.Output = []byte(`{"status":"quote","default":true,"total":4112.8,"lines":[
 {"coverage":"三者险","choice":"300万","premium":1210},
 {"coverage":"乘客险","choice":"3万","premium":62.4},
 {"coverage":"司机险","choice":"3万","premium":20.4},
 {"coverage":"车损险","choice":"12万","premium":1450},
 {"coverage":"交强险","premium":950},
 {"coverage":"车船税","premium":420}]}`)
	e := confirmationEngine()
	e.opts.Cfg = config.Default()
	e.opts.Cfg.Duplex.QuoteInterruptionRecovery = true
	snap, version := e.memorySnapshot()
	task.Request = tools.Request{Memory: snap, MemoryVersion: version}
	e.tools.lastResult = nil
	_, spoken, _ := e.quoteResultPrefix(taskDelivery{task: task}, version, false)
	cb := &Turn{ID: "readout", QuoteResult: true}
	cb.setQuoteReadout(task, spoken)
	spoken = cb.Readout
	parts := quoteSections(spoken)
	if len(parts) != 5 {
		t.Fatalf("want total and four short groups, got %q", parts)
	}
	if got, want := firstQuoteSegment(spoken, segment.DefaultConfig()), firstQuoteSegment(task.Tool.ReadoutFor(task.Result.Output), segment.DefaultConfig()); got != want || got != "一共4112.8元。" {
		t.Fatalf("changed first segment %q, want %q", got, want)
	}
	for i, terms := range [][]string{{"4112.8元"}, {"三者险", "300万", "1210元"}, {"乘客险", "司机险", "各保3万", "62.4元", "20.4元"}, {"车损险", "12万", "1450元"}, {"交强险", "950元", "车船税", "420元"}} {
		for _, term := range terms {
			if !strings.Contains(parts[i], term) {
				t.Errorf("group %d missing %q in %q", i, term, parts[i])
			}
		}
	}
	if strings.Join(cb.readoutGroups, "") != spoken {
		t.Fatal("speech groups diverge from receipt text")
	}
	e.startQuoteDelivery(task, cb)
	heard := strings.Join(parts[:2], "")
	e.noteQuotePlayback(cb, PlaybackReport{SpokenText: heard + "乘客险", completedText: heard}, true)
	for i, s := range cb.quoteDelivery.sections {
		if s.Complete != (i < 2) {
			t.Fatalf("incorrect playback progress at %d (%+v)", i, s)
		}
	}
	heard = strings.Join(parts[:len(parts)-1], "")
	e.noteQuotePlayback(cb, PlaybackReport{SpokenText: heard, completedText: heard}, true)
	if !e.revisionNeedsBreakdown(nil, &Turn{Transcript: "调整一下保额。"}, snap) {
		t.Fatal("outstanding final fee group lost on revision")
	}

}

func TestDefaultQuoteGroupsKeepCustomContentAndDifferentLimits(t *testing.T) {
	task := defaultReadoutTask(t)
	task.Result.Output = []byte(`{"status":"quote","default":true,"total":35.05,"lines":[{"coverage":"甲险","choice":"2万","premium":15},{"coverage":"乙险","choice":"5万","premium":20.05},{"coverage":"丙险","premium":0}]}`)
	rendered := task.Tool.ReadoutFor(task.Result.Output)
	turn := new(Turn)
	turn.setQuoteReadout(task, rendered)
	if len(turn.readoutGroups) != 4 || strings.Contains(turn.Readout, "各保") || !strings.Contains(turn.Readout, "甲险保2万，保费是15元。乙险保5万，保费是20.05元。丙险是0元。") {
		t.Fatalf("amounts changed %q", turn.Readout)
	}
	for _, custom := range []string{"", "只报总价35.05元。", rendered + "报价以核保为准。", strings.Replace(rendered, "丙险保费0元", "丙险暂时算不了", 1)} {
		var cb Turn
		cb.setQuoteReadout(task, custom)
		if cb.Readout != custom || len(cb.readoutGroups) != 0 {
			t.Fatalf("changed configured readout %q", custom)
		}
	}
	task.Result.Output = []byte(strings.Replace(string(task.Result.Output), `"default":true`, `"default":false`, 1))
	var changed Turn
	changed.setQuoteReadout(task, rendered)
	if changed.Readout != rendered || len(changed.readoutGroups) != 0 {
		t.Fatal("revised quote entered default grouping")
	}
}
