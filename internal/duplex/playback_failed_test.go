package duplex

import (
	"testing"
	"time"
)

func TestFailedSegmentPreservesOnlyCompletedText(t *testing.T) {
	for _, before := range []string{"", "The first point."} {
		e, turn := groupedQuestions(t)
		p := NewPlayer(PlayerConfig{Rate: 8000}, func(string, []byte, time.Time) {})
		var cuts []TruncationReport
		p.OnTruncate(func(r TruncationReport) { cuts = append(cuts, r) })
		p.OnTurnDone(func(PlaybackReport) { t.Fatal("broken stream reported a complete response") })
		s := Segment{owner: turn, Gen: turn.Generation, Revision: turn.Revision, TurnID: turn.ID, content: true}
		play := func(text string) {
			s.Kind, s.Text = SegBegin, text
			p.beginSegment(&e.gen, s)
			s.Kind, s.PCM = SegAudio, make([]byte, 106*16)
			p.playAudio(&e.gen, s)
		}
		if before != "" {
			play(before)
			s.Kind = SegMark
			p.markSegment(&e.gen, s)
		}
		play("The remainder has not played.")
		s.Kind, s.synthesisFailed = SegEnd, true
		stale := s
		stale.Revision++
		p.finishTurn(&e.gen, stale)
		if !p.Active() || len(cuts) != 0 {
			t.Fatal("stale error closed the current answer")
		}
		p.finishTurn(&e.gen, s)
		p.finishTurn(&e.gen, s)
		if p.Active() || len(cuts) != 1 || cuts[0].SpokenText != before || cuts[0].completedText != before || cuts[0].validTurn() != turn {
			t.Fatalf("playback credit after failure: %+v", cuts)
		}
	}
}
