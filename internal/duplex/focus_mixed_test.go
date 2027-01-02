package duplex

import (
	"log/slog"
	"testing"

	"github.com/chuanmingliu/golive/internal/focus"
)

func mixedFocusEngine(callerFrom, callerTo int64) *Engine {
	tr := focus.NewTracker(focus.Config{})
	tr.Pin(0)
	for i := int64(0); i < 2400; i += 20 {
		p := []float32{0, 1}
		if i >= callerFrom && i < callerTo {
			p = []float32{1, 0}
		}
		tr.Observe(focus.Frame{StartMS: i, EndMS: i + 20, P: p})
	}
	return &Engine{log: slog.Default(), focus: &focusState{tracker: tr}, uttQuietIgnored: true, uttVerdict: uttIgnored, speechEndMS: 2400}
}

func TestFocusMaskedCallerAtAnswer(t *testing.T) {
	for _, tc := range []struct {
		ms   int64
		keep bool
	}{{400, true}, {200, false}, {0, false}} {
		e := mixedFocusEngine(1200, 1200+tc.ms)
		e.focus.tracker.Mask(700, 1700)
		for _, end := range []int64{2100, 2400} {
			if a := e.focusAnswerAttribution(0, end); (a.Primary > 0) != tc.keep {
				t.Errorf("caller %dms end %d: %+v", tc.ms, end, a)
			}
		}
	}
}

func TestFocusMixedFinalClose(t *testing.T) {
	for _, tc := range []struct {
		from, to int64
		keep     bool
	}{
		{700, 900, true}, {1200, 1400, false}, {1200, 1800, true}, {0, 0, false}, {500, 600, false},
	} {
		e := mixedFocusEngine(tc.from, tc.to)
		e.focusRecheckQuietClose()
		if e.ignoring() == tc.keep {
			t.Errorf("caller %d-%d: verdict %d", tc.from, tc.to, e.uttVerdict)
		}
	}
}

func TestFocusMixedContinuationAfterOverlap(t *testing.T) {
	for _, masked := range []bool{false, true} {
		e := mixedFocusEngine(1200, 1600)
		tr := e.focus.tracker
		if masked {
			tr.Mask(700, 1700)
		}
		for i := int64(2400); i < 4800; i += 20 {
			p := []float32{0, 1}
			if i >= 3600 && i < 3800 {
				p = []float32{1, 0}
			}
			tr.Observe(focus.Frame{StartMS: i, EndMS: i + 20, P: p})
		}
		e.utterStartMS, e.speechEndMS = 2400, 4800
		e.focusRecheckQuietClose()
		if e.ignoring() == masked {
			t.Errorf("masked %t: verdict %d", masked, e.uttVerdict)
		}
	}
}
