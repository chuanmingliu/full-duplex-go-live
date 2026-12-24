package duplex

import (
	"context"
	"testing"
)

func TestCombinedCutInsideLastPoint(t *testing.T) {
	for _, tc := range []struct{ name, partial, want string }{
		{"completed first half", "内壁减少热传导，", "杯盖能减少蒸发。"},
		{"cut first word", "", "内壁减少热传导，杯盖能减少蒸发。"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, turn := groupedQuestions(t)
			text := turn.combinedText(`{"1":"热量通过接触传递。","2":"真空减少传导。","3":"内壁减少热传导，杯盖能减少蒸发。"}`)
			pipe := &speechPipe{turn: turn, in: make(chan speechInput, 8), ctx: context.Background()}
			pipe.pushCombined(text)
			if len(pipe.in) != 4 {
				t.Fatalf("expected four distinct audio spans, got %d", len(pipe.in))
			}
			e.settleCombined(turn, "热量通过接触传递。真空减少传导。"+tc.partial, true)
			q := &e.obligations
			if len(q.stack) != 1 {
				t.Fatal("incorrect outstanding points")
			}
			retry := e.tracker.Begin("", false)
			q.bindResume(retry, q.next())
			got := retry.combinedText(`{"1":"内壁减少热传导，杯盖能减少蒸发。"}`)
			if got != tc.want {
				t.Fatalf("retry %q want %q", got, tc.want)
			}
			e.finishObligation(retry, got)
			if q.pending() {
				t.Fatal("remaining clause did not close")
			}
		})
	}
}
func TestCombinedPreservesNumbersAndShortIntros(t *testing.T) {
	for _, s := range []string{"It can hold 12,000 liters of water.", "说到隔热，真空减少热量传递。", "热量从高温处，传向低温处。"} {
		if _, tail := recoverySplit(s); tail != "" {
			t.Fatal(s)
		}
	}
	if _, tail := recoverySplit("The inner wall reduces conduction, the lid slows evaporation."); tail != "the lid slows evaporation." {
		t.Fatal(tail)
	}
}
