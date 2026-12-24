package duplex

import (
	"encoding/binary"

	"github.com/chuanmingliu/golive/internal/audio"
)

// The PCM clock keeps its full duration, including padding between clauses.
// Only a finalized segment can finish early, after at least 35 ms of near
// silence. Never infer completion from an estimated character position.
func (s spokenSpan) heardBy(at float64) bool {
	return s.endMS <= at || s.tailPlayed(at)
}

func (s spokenSpan) tailPlayed(at float64) bool {
	return s.voiceEndMS > 0 && at >= s.voiceEndMS+35
}

// Reserve the entire block before it leaves the queue. An interruption can
// arrive while the player is still pacing the first frame of the block.
func (p *Player) noteBlockLocked(pcm []byte) {
	format := audio.PCM16(p.cfg.Rate)
	p.bufferEndMS = p.emittedMS + format.DurationMS(pcm)
	if n := lastVoiceByte(pcm); n > 0 {
		p.pendingVoiceEndMS = p.emittedMS + format.DurationMS(pcm[:n])
	}
}

// The threshold is about -60 dBFS. Scan backwards, usually just a sample
// or two. An entirely quiet block must not erase the preceding voice end.
func lastVoiceByte(pcm []byte) int {
	for n := len(pcm) &^ 1; n > 0; n -= 2 {
		v := int16(binary.LittleEndian.Uint16(pcm[n-2 : n]))
		if v > 32 || v < -32 {
			return n
		}
	}
	return 0
}

// A pause in an open stream is not proof of completion. Require the matching
// closing mark and check *all* the queued PCM before using the audible end.
func (p *Player) pendingSpanLocked() spokenSpan {
	s := spokenSpan{text: p.pendingText, endMS: max(p.emittedMS, p.bufferEndMS)}
	voiceEnd := p.pendingVoiceEndMS
	for _, seg := range p.queue {
		if !p.matchesSegmentLocked(seg) {
			break
		}
		if seg.Kind == SegMark {
			if seg.Text == "" || seg.Text == p.pendingText {
				s.voiceEndMS = voiceEnd
			}
			break
		}
		if seg.Kind != SegAudio {
			break
		}
		if voiceEnd > 0 && lastVoiceByte(seg.PCM) > 0 {
			voiceEnd = 0
		}
		s.endMS += audio.PCM16(p.cfg.Rate).DurationMS(seg.PCM)
	}
	return s
}
