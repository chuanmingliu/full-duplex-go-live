package duplex

import (
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/live"
)

func TestRecapCutKeepsOnlyRealRemainder(t *testing.T) {
	const question = "杯盖能保温吗？"
	const body = "杯盖可以减少热量流失，对保温很有帮助。"
	const recap = "杯盖确实是可以保温的呀。"
	for _, tc := range []struct {
		name, request, complete, segment, rest string
		gap                                    float64
		omit                                   bool
	}{
		{"late cut", question, body, recap, "", 109, true},
		{"still speaking", question, body, recap, "", 500, false},
		{"no recap particle", question, body, "杯盖确实是可以保温的。", "", 109, false},
		{"unfinished follow-on", question, body, recap, "还得注意密封。", 109, false},
		{"polarity changed", question, body, "杯盖其实不能保温的呀。", "", 109, false},
		{"new condition", question, body, "杯盖只有密封时才保温的呀。", "", 109, false},
		{"amount", question, body, "杯盖可以保温三小时呀。", "", 109, false},
		{"empty prefix", question, "", recap, "", 109, false},
		{"new topic", question, body, "杯身也是可以保温的呀。", "", 109, false},
		{"two questions", "杯盖和杯身能保温吗？", body, recap, "", 109, false},
		{"new predicate", question, body, "杯盖需要定期清洗的呀。", "", 109, false},
		{"replay shape", "玻璃单独破碎能赔吗？", "单独的玻璃险没加，只有伴随其他部位损坏时才能一起赔。", "单独碎掉的玻璃，这份方案是不赔的哈。", "", 109, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _, _, _ := newAckHandoffTest(t)
			e.opts.Cfg.Duplex.InterruptionRecovery = true
			turn := e.tracker.Begin(tc.request, false)
			e.commitTurn(turn)
			turn.mu.Lock()
			turn.Response = tc.complete + tc.segment + tc.rest
			turn.finalAnswer = true
			turn.mu.Unlock()
			p := e.player
			p.mu.Lock()
			p.owner, p.activeTurn, p.activeGen, p.activeRevision = turn, turn.ID, turn.Generation, turn.Revision
			p.turnStarted = time.Now()
			p.cfg.Paced = false
			p.emittedMS = 11097 - tc.gap
			p.spoken = []spokenSpan{{text: tc.complete, endMS: 8416}, {text: tc.segment, endMS: 11097, voiceEndMS: 11078}}
			p.mu.Unlock()
			if got := e.interruptionSnapshot(); (got == nil) != tc.omit {
				t.Fatalf("unexpected snapshot %+v, want omitted %v", got, tc.omit)
			}
			if tc.omit {
				if _, complete, cut := p.interruptionBoundary(); complete != tc.complete || cut != tc.segment {
					t.Fatal("relevance changed playback credit")
				}
				p.mu.Lock()
				p.pendingText, p.spoken = tc.segment, p.spoken[:1]
				p.pendingFrom = 8416
				p.mu.Unlock()
				if e.interruptionSnapshot() == nil {
					t.Fatal("open stream treated as complete")
				}
			}
		})
	}
}

func TestOnlyRestatedDefinitionRetires(t *testing.T) {
	for _, tc := range []struct {
		spoken, draft string
		retire        bool
	}{
		{"我慢点说。真空指的是几乎没有物质的空间。好。", "", true},
		{"真空是几乎没有物质的空间。", "", true},
		{"真空是几乎没有物质的空间。", "但并非完全没有物质。", false},
		{"真空指的是几乎没有物质的空间", "", false},
		{"真空不是几乎没有物质的空间。", "", false},
		{"宇宙指的是几乎没有物质的空间。", "", false},
		{"真空指的是几乎没有空气的空间。", "", false},
		{"有人问真空是几乎没有物质的空间吗？", "", false},
	} {
		other := &speechObligation{checkpoint: live.InterruptionContext{Request: "杯盖为什么保温？"}}
		o := &speechObligation{checkpoint: live.InterruptionContext{Request: "什么是真空？", Segment: "真空就是几乎没有物质的空间。", Draft: tc.draft}}
		q := obligationQueue{stack: []*speechObligation{other, o}}
		q.settleForeground(tc.spoken)
		if (len(q.stack) == 1) != tc.retire || len(q.stack) == 0 || q.stack[0] != other {
			t.Errorf("incorrect completion for %q %q", tc.spoken, tc.draft)
		}
	}
}
