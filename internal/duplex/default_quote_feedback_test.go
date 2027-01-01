package duplex

import (
	"context"
	"strings"
	"testing"

	"github.com/chuanmingliu/golive/internal/provider/mock"
)

func TestDefaultPriceRequestFinishesOnLastReadoutGroup(t *testing.T) {
	cfg := testConfig()
	cfg.Duplex.QuoteInterruptionRecovery = true
	c := newCollector(cfg.ClientRate)
	e := New(Options{Cfg: cfg}, Deps{TTS: mock.NewTTS(), Emit: c.emit})
	e.ctx = context.Background()
	t.Cleanup(e.Close)
	e.tools = confirmationEngine().tools
	task := defaultReadoutTask(t)
	task.ID = "default"
	task.Result.Output = []byte(`{"status":"quote","default":true,"total":88,"lines":[{"coverage":"甲险","choice":"2万","premium":15},{"coverage":"乙险","choice":"5万","premium":20},{"coverage":"丙险","premium":53}]}`)
	turn := e.tracker.Begin("", false)
	turn.QuoteResult = true
	turn.setQuoteReadout(task, task.Tool.ReadoutFor(task.Result.Output))
	e.commitTurn(turn)
	e.startQuoteDelivery(task, turn)
	for _, request := range []string{"先按默认方案报个总价，哪一项最贵？", "这个方案怎么样？", "按默认方案报价，再解释下免赔额。", ""} {
		turn.originRequest = request
		if e.playDefaultPriceRequest(turn, task) {
			t.Fatalf("lost continuation for %q", request)
		}
	}
	turn.originRequest = "先按默认，方案报个总价吧。"
	if !e.playDefaultPriceRequest(turn, task) || !turn.Scripted || turn.Response != strings.Join(turn.readoutGroups, "") ||
		!strings.HasSuffix(turn.Response, "丙险是53元。") {
		t.Fatalf("unexpected readout %q", turn.Response)
	}
	heard := turn.readoutGroups[0]
	e.noteQuotePlayback(turn, PlaybackReport{SpokenText: heard + "甲险", completedText: heard}, true)
	for i, s := range turn.quoteDelivery.sections {
		if s.Complete != (i == 0) {
			t.Fatalf("incorrect recovery after cutting group %d: %+v", i, s)
		}
	}
}
