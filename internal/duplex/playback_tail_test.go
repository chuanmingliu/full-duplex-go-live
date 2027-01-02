package duplex

import (
	"encoding/binary"
	"testing"
	"time"
)

// Reproduce a nested interruption 71ms before the segment mark. The caller
// heard the last word only when the rest of the synthesized audio was quiet.
func TestCombinedCutDuringClauseTail(t *testing.T) {
	for _, tc := range []struct {
		name      string
		voiceMS   int
		remaining int
	}{
		{"silent tail", 2360, 2}, {"still speaking", 2508, 3}, {"short pause", 2420, 3}, {"no voice evidence", 0, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, turn := groupedQuestions(t)
			turn.combinedText(`{"1":"Heat travels by contact,","2":"a vacuum limits conduction.","3":"The lid reduces evaporation."}`)
			const first = "Heat travels by contact,"
			p := NewPlayer(PlayerConfig{Rate: 8000}, func(string, []byte, time.Time) {})
			seg := Segment{owner: turn, Gen: turn.Generation, Revision: turn.Revision, TurnID: turn.ID, Kind: SegBegin, Text: first, content: true}
			p.beginSegment(&e.gen, seg)
			seg.Kind = SegAudio
			pcm := make([]byte, 2508*16)
			for i := 0; i < len(pcm); i += 2 {
				sample := uint16(18)
				if i < tc.voiceMS*16 {
					sample = 990
				}
				binary.LittleEndian.PutUint16(pcm[i:], sample)
			}
			seg.PCM = pcm[:2420*16]
			p.playAudio(&e.gen, seg)
			seg.PCM = pcm[2420*16:]
			p.playAudio(&e.gen, seg)
			seg.Kind = SegMark
			p.markSegment(&e.gen, seg)
			seg.Kind, seg.Text = SegBegin, "a vacuum limits conduction."
			p.beginSegment(&e.gen, seg)
			if len(p.spoken) != 1 || p.spoken[0].endMS != 2508 {
				t.Fatalf("incorrect PCM boundary %+v", p.spoken)
			}
			// Freeze the observed playhead, leaving the full buffer accounted.
			p.emittedMS = 2437
			owner, completed, cut := p.interruptionBoundary()
			if owner != turn || (completed == first) != (tc.remaining == 2) || (p.spokenPrefixLocked(2437) == first) != (tc.remaining == 2) {
				t.Fatalf("boundary completed %q cut %q prefix %q", completed, cut, p.spokenPrefixLocked(2437))
			}
			e.settleCombined(turn, completed, true)
			if len(e.obligations.stack) != tc.remaining {
				t.Fatalf("remaining %d", len(e.obligations.stack))
			}
		})
	}
}

func TestPendingTailNeedsClosingMark(t *testing.T) {
	_, turn := groupedQuestions(t)
	p := NewPlayer(PlayerConfig{Rate: 8000}, nil)
	p.activeTurn, p.activeGen, p.activeRevision, p.owner = turn.ID, turn.Generation, turn.Revision, turn
	p.pendingText = "The lid reduces evaporation."
	p.emittedMS, p.bufferEndMS, p.pendingVoiceEndMS = 350, 410, 300
	seg := Segment{owner: turn, Gen: turn.Generation, Revision: turn.Revision, TurnID: turn.ID, Kind: SegAudio, PCM: make([]byte, 160)}
	mark := seg
	mark.Kind = SegMark
	for _, tc := range []struct {
		name  string
		queue []Segment
		heard bool
	}{
		{"still streaming", nil, false}, {"more audio pending", []Segment{seg}, false},
		{"queued silence then mark", []Segment{seg, mark}, true},
		{"final block still being paced", []Segment{mark}, true},
	} {
		p.queue = tc.queue
		if got := p.pendingSpanLocked().tailPlayed(350); got != tc.heard {
			t.Errorf("%s credited %t", tc.name, got)
		}
	}
	p.queue = []Segment{seg, mark}
	binary.LittleEndian.PutUint16(seg.PCM, 0x8000)
	if p.pendingSpanLocked().tailPlayed(350) {
		t.Fatal("dropped audible suffix after internal pause")
	}
	p.resetTurnLocked()
	if p.pendingVoiceEndMS != 0 || p.bufferEndMS != 0 {
		t.Fatal("voice evidence carried to a new turn")
	}
}

func TestFinalAnswerRequiresFullPlayback(t *testing.T) {
	const answer = "The lid reduces evaporation."
	turn := &Turn{Response: answer}
	if turn.answerPlayed(answer) {
		t.Fatal("stream still open")
	}
	turn.finalAnswer = true
	if !turn.answerPlayed(answer) || turn.answerPlayed("The lid reduces") || turn.answerPlayed("The lid reduces heat.") {
		t.Fatal("incorrect credit for the final clause")
	}
	turn.Response = "I'm still checking."
	if turn.answerPlayed(turn.Response) {
		t.Fatal("counted an operation acknowledgement")
	}
}

func TestFinalAnswerRetiresOnlyItsOwnRetry(t *testing.T) {
	e, turn := groupedQuestions(t)
	e.settleCombined(turn, "", false)
	q := &e.obligations
	retry := e.tracker.Begin("", false)
	q.bindResume(retry, q.next())
	retry.Response = "Heat travels by contact."
	retry.finalAnswer = true
	cp := q.next().checkpoint
	cp.ItemID, cp.Revision, cp.Completed, cp.Draft = retry.ID, retry.Revision, retry.Response, ""
	e.enqueueSpeech(cp)
	if len(q.stack) != 2 || q.next().checkpoint.Request != "What is a vacuum?" {
		t.Fatal("replayed the completed point or lost the next one")
	}
}
