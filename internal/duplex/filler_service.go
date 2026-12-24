package duplex

import (
	"context"
	"encoding/binary"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/chuanmingliu/golive/internal/audio"
	"github.com/chuanmingliu/golive/internal/endpoint"
	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/provider"
	"github.com/chuanmingliu/golive/internal/tools"
)

// The engine loop owns selection. Once selected, the player owns cancellation
// and drains the remaining synthesis chunks before the queued main reply.
type fillerCandidate struct {
	id, hypothesis, text, failure string
	utterance                     int64
	version                       int
	ctx                           context.Context
	cancel                        context.CancelFunc
	frames                        chan []byte
}

func (e *Engine) loadFillerConfig() {
	base := e.opts.Cfg.ToolsBaseURL
	if base == "" {
		return
	}
	token := e.toolsToken()
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		cfg, err := tools.FetchFillerService(base, token, 2*time.Second)
		if err != nil {
			return
		}
		e.post(func() { e.fillerConfig = cfg })
		profile := e.opts.Cfg
		if !cfg.Enabled || (profile.Duplex.Opener && profile.Duplex.PhraseCache) || e.deps.TTS == nil {
			return
		}
		// Panel-only enablement may follow a profile that never warmed openers.
		// Use this session's voice, language and rate for its template backbone.
		profile.Voice = e.opts.Voice
		profile.Language = e.opts.Language
		profile.ClientRate = e.opts.ClientRate
		texts := append([]string(nil), profile.Duplex.OpenerPhrases...)
		texts = append(texts, profile.Duplex.OpenerQuestionPhrases...)
		if openers, err := tools.FetchOpeners(base, token, 2*time.Second); err == nil {
			e.post(func() { e.openers = openers })
			texts = append(texts, openers.Phrases()...)
		}
		_, _ = WarmTexts(e.ctx, profile, e.deps.TTS, texts, e.log)
	}()
}

func (e *Engine) fillerEvent(c *fillerCandidate, turn, stage, text, reason string, at time.Time) {
	e.deps.Emit(live.BackchannelStageEvent{Envelope: live.Envelope{Type: live.ExtBackchannelStage}, Role: "opener", Source: "generated", ItemID: c.id, TurnID: turn, Stage: stage, Text: text, Reason: reason, AtMS: at.Sub(e.startAt).Milliseconds(), ConfigVersion: c.version})
}
func (e *Engine) discardFiller(reason string) {
	if c := e.filler; c != nil {
		c.cancel()
		e.filler = nil
		e.fillerEvent(c, "", "skipped", "", reason, time.Now())
	}
}

// A plain acknowledgement remains valid across ASR rewrites of the same utterance.
// Anything that mentions the request, an amount or an action must still match
// the final hypothesis. Callers separately enforce utterance identity.
var neutralFiller = regexp.MustCompile(`^(嗯+|好|好的|行|了解|了解了|明白|明白了|我明白了|我听到了|我听清了|听到了|听清了|收到|收到了|知道了|我知道了)(我听到了|我听清了|我明白了|明白了|了解了)?$`)

func (c *fillerCandidate) matches(words string, preparing bool) bool {
	// While generation is pending, the eventual phrase may acknowledge any
	// revision of this utterance. Release still checks the completed text.
	if preparing && c.text == "" && c.failure == "" && c.ctx.Err() == nil {
		return true
	}
	if sameWords(words, c.hypothesis) {
		return true
	}
	if normalizeForCompare(words) == "" {
		return false
	}
	return neutralFiller.MatchString(normalizeForCompare(c.text))
}

func (e *Engine) prepareFiller() {
	if !e.fillerConfig.Enabled || !e.userOpen || e.asrRun == nil || e.hold != nil || e.muted || e.ignoring() || e.hangingUp() || e.deps.LLM == nil || e.deps.TTS == nil {
		return
	}
	if turn := e.liveSpeculation(); turn != nil && turn.Opened != "" {
		return
	}
	words := strings.TrimSpace(pauseWords(e.asrRun))
	if e.quoteConversation() && len([]rune(NormalizePhrase(words))) <= shortQuoteUtteranceRunes {
		return
	}
	if e.fillerUtterance != e.utterStartMS || time.Since(e.fillerWindow) > 5*time.Second {
		e.fillerWindow = time.Now()
		e.fillerUtterance = e.utterStartMS
		e.fillerAttempts = 0
	}
	if c := e.filler; c != nil {
		if c.utterance == e.utterStartMS && c.matches(words, true) {
			return
		}
		e.discardFiller("transcript_revised")
	}
	if utf8.RuneCountInString(words) < 2 || e.fillerAttempts >= 8 || time.Since(e.fillerAttemptAt) < 250*time.Millisecond {
		return
	}
	e.fillerAttempts++
	e.fillerAttemptAt = time.Now()
	ctx, cancel := context.WithTimeout(e.ctx, 5*time.Second)
	e.bcSeq++
	c := &fillerCandidate{id: fmt.Sprintf("opener_ai_%d", e.bcSeq), utterance: e.utterStartMS, hypothesis: words, version: e.fillerConfig.Version, ctx: ctx, cancel: cancel, frames: make(chan []byte, 32)}
	e.filler = c
	msgs := []provider.Message{{Role: provider.RoleSystem, Content: e.fillerConfig.Prompt}}
	for _, m := range e.history[max(0, len(e.history)-8):] {
		if (m.Role == provider.RoleUser || m.Role == provider.RoleAssistant) && m.Content != "" {
			msgs = append(msgs, provider.Message{Role: m.Role, Content: m.Content})
		}
	}
	msgs = append(msgs, provider.Message{Role: provider.RoleUser, Content: words})
	req := provider.LLMRequest{Model: e.opts.Cfg.BackendModel, Messages: msgs, MaxTokens: 32, DisableThinking: true}
	e.fillerEvent(c, "", "request_started", words, "", e.fillerAttemptAt)
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		defer close(c.frames)
		first := true
		var quiet []byte
		queue := func(pcm []byte) {
			select {
			case c.frames <- pcm:
			case <-ctx.Done():
			}
		}
		e.streamSidePhrase(ctx, req, false, func(stage, text string, at time.Time) {
			e.post(func() {
				if e.filler == c {
					if stage == "words_ready" {
						c.text = text
					}
					e.fillerEvent(c, "", stage, text, "", at)
				}
			})
		}, func(pcm []byte, at time.Time) {
			// Hold only trailing quiet. If another syllable arrives, restore the
			// interior pause. The first voiced chunk can still play immediately.
			end := len(pcm)
			for end >= 2 {
				v := int16(binary.LittleEndian.Uint16(pcm[end-2:]))
				if v > 327 || v < -327 {
					break
				}
				end -= 2
			}
			if end == 0 {
				quiet = append(quiet, pcm...)
				return
			}
			frame := append(quiet, pcm[:end]...)
			quiet = append([]byte(nil), pcm[end:]...)
			if first {
				frame = audio.TrimLeadingSilence(frame, e.opts.ClientRate, -40, openerLeadMS)
				first = false
				e.post(func() {
					if e.filler == c {
						e.fillerEvent(c, "", "audio_ready", "", "", at)
					}
				})
			}
			queue(frame)
		}, func() {
			if !first && len(quiet) > 0 {
				queue(quiet[:min(len(quiet), audio.PCM16(e.opts.ClientRate).BytesForMS(openerTailMS))])
			}
			queue(nil)
		}, func(reason string) {
			e.post(func() {
				if e.filler == c {
					c.failure = reason
					e.fillerEvent(c, "", "generation_failed", "", reason, time.Now())
				}
			})
		})
	}()
}

// An explicit coverage limit is a complete instruction. Naming the coverage
// alone leaves room for the amount after a breath. Forced ASR punctuation
// cannot turn a fragment into a complete thought.
var fillerAmountRequest = regexp.MustCompile(`(?:配个?|加到|改成|调整到|保额(?:改为|改成|设为)?)[零〇一二两三四五六七八九十百千万点0-9.]+(?:万|万元|元)$`)

func fillerThoughtComplete(text string) bool {
	words := withoutForcedStop(text)
	return endpoint.Classify(words) == endpoint.Complete || fillerAmountRequest.MatchString(normalizeForCompare(words))
}

// A missing, stale or late first frame takes exactly the cached-template path.
// There is no wait for the model or synthesizer at the turn boundary.
func (e *Engine) useFiller(turn *Turn, early bool) bool {
	c := e.filler
	if c == nil {
		return false
	}
	// Keep SILENCE for the normal boundary too. A revised hypothesis can
	// still invalidate this candidate if the caller continues.
	if early && c.failure == "model_silence" && c.matches(turn.Transcript, false) &&
		c.ctx.Err() == nil && c.utterance == e.utterStartMS {
		return true
	}
	defer func() {
		if e.filler == c {
			e.discardFiller("template_fallback")
		}
	}()
	if (e.userOpen && !early) || c.ctx.Err() != nil || c.utterance != e.utterStartMS || !c.matches(turn.Transcript, false) {
		return false
	}
	if c.failure == "model_silence" {
		e.discardFiller("model_silence")
		return true
	}
	if c.failure != "" || c.text == "" || c.text == e.lastSaidOpener {
		return false
	}
	select {
	case first := <-c.frames:
		if len(first) == 0 {
			return false
		}
		e.filler = nil
		e.stopListener("opener")
		turn.OpenerPlanned, turn.Opened = c.text, c.text
		turn.OpenedAt = time.Now()
		turn.OpenedMS = int64(audio.PCM16(e.opts.ClientRate).DurationMS(first))
		e.lastSaidOpener = c.text
		turn.MarkFirstSegment()
		seg := Segment{Gen: turn.Generation, TurnID: turn.ID, owner: turn, Revision: turn.Revision, Text: c.text, Kind: SegBegin}
		e.player.Enqueue(seg)
		seg.Kind, seg.PCM, seg.filler, seg.openerSource = SegAudio, first, c, "generated"
		turn.MarkFirstAudio()
		e.player.Enqueue(seg)
		turn.AppendResponse(c.text)
		e.fillerEvent(c, turn.ID, "released", c.text, "", turn.OpenedAt)
		return true
	default:
		return false
	}
}

func (p *Player) playFillerTail(gen *Generation, seg Segment) {
	c := seg.filler
	defer c.cancel()
	for p.allowed(seg, gen) {
		// A stalled tail must yield the floor to an already queued answer.
		timer := time.NewTimer(150 * time.Millisecond)
		select {
		case pcm, ok := <-c.frames:
			timer.Stop()
			if !ok {
				return
			}
			if pcm == nil {
				p.markSegment(gen, seg)
				return
			}
			seg.PCM = pcm
			p.playAudio(gen, seg)
		case <-timer.C:
			return
		case <-c.ctx.Done():
			timer.Stop()
			return
		}
	}
}
