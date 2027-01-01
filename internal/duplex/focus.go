package duplex

import (
	"context"
	"os"
	"strings"
	"time"

	"github.com/chuanmingliu/golive/internal/audio"
	"github.com/chuanmingliu/golive/internal/focus"
	"github.com/chuanmingliu/golive/internal/live"
	"github.com/chuanmingliu/golive/internal/metrics"
)

// Focus: keeping the conversation on one voice. See internal/focus for the
// idea; this file is where the engine uses it.
//
// The caller's audio is fed to a speaker-activity model in the background
// (focusPush). The model's labels run about half a second behind the audio,
// which is too late to decide whether a turn is over — the final transcript
// is in hand ~210 ms after the last sound — and early enough to abandon an
// answer, which takes ~650 ms more to become audio. So every turn begun on
// the caller's words is also noted here with the span of audio it answers
// (focusNote), and on new labels or each tick the span's attribution is asked for
// (judgeFocus): once most of it is labelled, an utterance that was mostly
// another voice's, with the primary silent, has its answer abandoned — before
// the first audio when that is still possible, with a "too late" in the log
// when it is not.
//
// The primary speaker is whoever first said enough after the greeting; the
// assistant's own voice coming back down the line is masked out by the
// moments the assistant was speaking, with a tail for the phone leg.

// focusState is the engine's side of the focus channel.
type focusState struct {
	scorer  focus.Scorer
	tracker *focus.Tracker
	// speakFrom is the audio-clock ms at which the assistant began speaking,
	// or -1 while it is silent.
	speakFrom int64
	// pending are turns awaiting a verdict, by turn id.
	pending map[string]*focusPending
	judged  int
	vetoed  int
	late    int
	// bargeIns is how many sounds over the answer were judged by the
	// labels, and kept how many of those kept the floor.
	bargeIns int
	kept     int
	// enrolments is how many times a target-speaker service has been told
	// the caller's voice (see enrolFocus); ignored counts utterances let go
	// by as not the caller's, with no turn made of them.
	enrolments int
	offered    int
	ignored    int
	// quietCloses counts turns taken because the caller's voice went quiet
	// while the line did not (maybeCloseOnCallerQuiet).
	quietCloses int
	// distrust says the enrolment did not match what followed (see
	// checkEnrolment): verdicts are logged and not acted on.
	distrust     bool
	checked      bool
	enrolledAtMS int64
	// lag is the model's own: its input buffer. Compute is on top.
	lag time.Duration
}

type focusPending struct {
	turn    *Turn
	startMS int64
	endMS   int64 // provisional while the utterance is open
	open    bool
	noted   time.Time
}

// focusEchoTailMS is how long after the assistant falls silent its voice can
// still be coming back down the line.
const focusEchoTailMS = 600

// focusEnrolMinMS is the least voiced audio an enrolment candidate may carry.
const focusEnrolMinMS = 600

// startFocus connects to the diarizer, when the profile asks for one. A
// connection that cannot be made is a session without focus, logged once.
func (e *Engine) startFocus(ctx context.Context) {
	d := e.opts.Cfg.Duplex
	if d.Focus == "" || (d.FocusURL == "" && e.focusDial == nil) {
		return
	}
	token := ""
	if d.FocusTokenFile != "" {
		if b, err := os.ReadFile(d.FocusTokenFile); err == nil {
			token = strings.TrimSpace(string(b))
		} else {
			e.log.Warn("focus: the token file could not be read; connecting without one", "file", d.FocusTokenFile, "err", err)
		}
	}
	dial := e.focusDial
	if dial == nil {
		dial = func(ctx context.Context) (focus.Scorer, error) { return focus.Dial(ctx, d.FocusURL, token, e.log) }
	}
	client, err := dial(ctx)
	if err != nil {
		e.log.Warn("focus: the diarizer is not available; this session goes on without focus", "err", err)
		return
	}
	fs := &focusState{scorer: client, tracker: focus.NewTracker(focus.Config{}), speakFrom: -1,
		pending: map[string]*focusPending{}, lag: client.Lag()}
	e.focus = fs
	e.log.Info("focus: on", "mode", d.Focus, "lag_ms", fs.lag.Milliseconds(), "veto_share", e.focusVetoShare(), "min_voiced_ms", e.focusMinVoicedMS(), "profile", d.FocusProfile)
	if en, ok := client.(focus.Enroller); ok && d.FocusProfile != "" {
		if err := en.EnrolProfile(d.FocusProfile); err != nil {
			e.log.Warn("focus: the kept profile could not be asked for", "err", err)
		}
	}
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		focus.Run(ctx, client, fs.tracker, func(focus.Frame) {
			// Observe has already updated the locked tracker. One wakeup covers
			// a burst of labels; never queue one closure per model frame.
			select {
			case e.focusReady <- struct{}{}:
			default:
			}
		})
	}()
}

// The same evidence gates as the audio/timer paths, now also run when the
// awaited evidence arrives. This does not guess the caller's identity, shorten
// a hold, or bypass transcript/backchannel checks. All state remains loop-owned.
func (e *Engine) onFocusEvidence() {
	e.maybeEarlyFinal()
	e.expireHold()
	e.judgeUtteranceFocus()
	e.judgeFocus()
	e.maybeCloseOnCallerQuiet()
}

func (e *Engine) focusVetoShare() float64 {
	if v := e.opts.Cfg.Duplex.FocusVetoShare; v > 0 {
		return v
	}
	return 0.7
}

func (e *Engine) focusMinVoicedMS() int64 {
	if v := e.opts.Cfg.Duplex.FocusMinVoicedMS; v > 0 {
		return int64(v)
	}
	return 240
}

// focusPush hands the caller's audio (pipeline rate) to the model.
func (e *Engine) focusPush(pcm []byte, atMS int64) {
	if e.focus == nil || len(pcm) == 0 {
		return
	}
	_ = e.focus.scorer.Push(pcm, atMS)
}

// focusSpeaking notes the assistant's voice going out, for masking.
func (e *Engine) focusSpeaking(speaking bool) {
	fs := e.focus
	if fs == nil {
		return
	}
	now := e.inputMS.Load()
	if speaking {
		if fs.speakFrom < 0 {
			fs.speakFrom = now
		}
		return
	}
	if fs.speakFrom >= 0 {
		fs.tracker.Mask(fs.speakFrom, now+focusEchoTailMS)
		fs.speakFrom = -1
	}
}

// focusNote records that turn answers the caller's audio from startMS to the
// end of the utterance (endMS, or the present if it is still open).
func (e *Engine) focusNote(turn *Turn, startMS, endMS int64, open bool) {
	fs := e.focus
	if fs == nil || turn == nil || turn.Transcript == "" {
		return
	}
	if p := fs.pending[turn.ID]; p != nil {
		p.turn, p.endMS, p.open = turn, endMS, open
		return
	}
	fs.pending[turn.ID] = &focusPending{turn: turn, startMS: startMS, endMS: endMS, open: open, noted: time.Now()}
}

// focusUtteranceClosed fixes the end of any pending span still open.
func (e *Engine) focusUtteranceClosed(endMS int64) {
	fs := e.focus
	if fs == nil {
		return
	}
	for _, p := range fs.pending {
		if p.open {
			p.endMS, p.open = endMS, false
		}
	}
}

// A playback cut masks the just-played audio and its echo tail. That can
// remove the very caller frames that justified yielding. Check the same
// span with the echo speaker excluded before cancelling the reply.
func (e *Engine) focusAnswerAttribution(start, end int64) focus.Attribution {
	tr := e.focus.tracker
	a := tr.Attribute(start, end)
	if a.Known && a.Primary == 0 && a.VoicedMS >= e.focusMinVoicedMS() && a.Others >= e.focusVetoShare() {
		if over := tr.AttributeOver(start, end); callerSpeaksOver(over) {
			return over
		}
	}
	return a
}

// A low caller share at the quiet-close check is provisional. The line
// stayed open, so use the final labels before discarding the transcript.
// Require unmasked caller speech. A brief late interjection in a background
// announcement alone is insufficient.
func (e *Engine) focusRecheckQuietClose() {
	if !e.uttQuietIgnored || !e.ignoring() || e.focus == nil || e.hold != nil {
		return
	}
	tr := e.focus.tracker
	start, end := e.utterStartMS, e.speechEndMS
	a := tr.Attribute(start, end)
	if !a.Known || a.Coverage < 0.8 || a.Primary*float64(a.VoicedMS) < 160 {
		return
	}
	if a.Primary < quietCloseIgnoreShare && !callerSpeaksOver(a) {
		// The caller may have begun the request, or continued directly
		// across a split after speaking over playback.
		first := tr.Attribute(start, min(start+1000, end))
		if first.Primary*float64(first.VoicedMS) < 160 {
			from := max(0, start-2000)
			if !tr.MaskedWithin(from, start) || !callerSpeaksOver(tr.AttributeOver(from, start)) {
				return
			}
		}
	}
	e.uttVerdict = uttCaller
	e.log.Info("focus: retained caller speech at final close", "primary_share", round2(a.Primary), "voiced_ms", a.VoicedMS)
}

// judgeFocus is called on each tick.
func (e *Engine) judgeFocus() {
	fs := e.focus
	if fs == nil || len(fs.pending) == 0 {
		return
	}
	now := e.inputMS.Load()
	for id, p := range fs.pending {
		if p.turn.Dead() || (!e.tracker.IsCurrent(p.turn) && e.liveSpeculation() != p.turn) {
			delete(fs.pending, id)
			continue
		}
		endMS := p.endMS
		if p.open {
			endMS = now
		}
		a := e.focusAnswerAttribution(p.startMS, endMS)
		labelledTo := fs.tracker.LabelledTo()
		if !a.Known {
			if labelledTo > endMS+1500 {
				delete(fs.pending, id) // nobody enrolled yet; nothing to compare with
			}
			continue
		}
		if a.Coverage < 0.8 {
			if labelledTo > endMS+2000 || time.Since(p.noted) > 4*time.Second {
				// The labels never came; give up on this one quietly.
				delete(fs.pending, id)
			}
			continue
		}
		if p.open {
			// Judged on what is labelled so far; the rest comes when the
			// utterance closes. Only a clear "somebody else" acts now.
			if a.Others < e.focusVetoShare() || a.VoicedMS < e.focusMinVoicedMS() || a.Primary > 0 {
				continue
			}
		}
		delete(fs.pending, id)
		fs.judged++
		// Another voice's only when the caller is in none of it: under a
		// show the caller's own windows score as a mixture and come out
		// half "other", and four of the caller's answers were dropped on
		// that (the 23:20 call). A mixture is the caller talking.
		others := a.VoicedMS >= e.focusMinVoicedMS() && a.Others >= e.focusVetoShare() && a.Primary == 0
		t := p.turn.Timings()
		heard := !t.FirstAudioOut.IsZero()
		e.log.Debug("focus: utterance attributed", "turn", p.turn.ID, "primary_share", round2(a.Primary), "others_share", round2(a.Others),
			"voiced_ms", a.VoicedMS, "coverage", round2(a.Coverage), "primary_speaker", fs.tracker.Primary(),
			"labelled_lag_ms", now-labelledTo, "another_voice", others, "heard", heard)
		e.deps.Emit(live.FocusEvent{Envelope: live.Envelope{Type: live.ExtFocus}, TurnID: p.turn.ID,
			PrimaryShare: round2(a.Primary), OthersShare: round2(a.Others), VoicedMS: a.VoicedMS, Coverage: round2(a.Coverage),
			Primary: fs.tracker.Primary(), AnotherVoice: others, Vetoed: others && !heard && e.focusActs()})
		if !others {
			continue
		}
		if !e.focusActs() {
			e.log.Info("focus: an utterance was mostly another voice (observing only)", "turn", p.turn.ID, "others_share", round2(a.Others))
			continue
		}
		if heard {
			fs.late++
			e.log.Info("focus: another voice's utterance was answered before the labels came", "turn", p.turn.ID,
				"others_share", round2(a.Others), "first_audio_out_ms", t.FirstAudioOut.Sub(t.SpeechEndAt).Milliseconds())
			metrics.Default().FocusLate()
			continue
		}
		fs.vetoed++
		e.log.Info("focus: vetoing the answer: the utterance was another voice's", "turn", p.turn.ID,
			"others_share", round2(a.Others), "voiced_ms", a.VoicedMS, "waited_ms", time.Since(p.noted).Milliseconds())
		metrics.Default().FocusVetoed()
		e.vetoTurn(p.turn)
	}
}

// vetoTurn drops an answer and the words it answered, before anybody heard
// either.
func (e *Engine) vetoTurn(turn *Turn) {
	// Its words are not the caller's: they do not go into the conversation.
	if e.recordedUser == nil {
		e.recordedUser = map[string]bool{}
	}
	e.recordedUser[turn.ID] = true
	if e.lastCommitted == turn {
		if turn.repliedToQuestion {
			e.awaitingReply = true
		}
		if e.pendingInterruption == nil {
			e.pendingInterruption = turn.interruption
		}
		e.lastCommitted = nil
	}
	if e.liveSpeculation() == turn {
		e.abandonSpeculation("the utterance was another voice's")
		return
	}
	turn.kill()
	e.forgetDelegation(delegationIDOf(turn))
	e.cancelBackend()
	if e.delegatedTurn == turn {
		e.delegatedTurn = nil
	}
	if e.tracker.IsCurrent(turn) {
		e.gen.Bump()
		e.abortSpeech()
		e.tracker.Abandon()
	}
	e.watch.Rearm()
}

// focusSummary is one line at the end of the call.
func (e *Engine) focusSummary() {
	fs := e.focus
	if fs == nil {
		return
	}
	e.log.Info("focus: this call", "judged", fs.judged, "vetoed", fs.vetoed, "too_late", fs.late,
		"barge_ins_judged", fs.bargeIns, "barge_ins_kept", fs.kept, "quiet_closes", fs.quietCloses, "echo_speaker", fs.tracker.Echo(),
		"primary_speaker", fs.tracker.Primary(), "handovers", fs.tracker.Handovers())
	_ = fs.scorer.Close()
}

func round2(f float64) float64 { return float64(int(f*100+0.5)) / 100 }

// bargeInVerdict is what the labels say about a sound over the answer.
type bargeInVerdict int

const (
	// bargeInYield: the caller's voice, or no labels to say otherwise in
	// time; the answer is cut as it always was.
	bargeInYield bargeInVerdict = iota
	// bargeInKeep: not the caller's voice; the answer carries on.
	bargeInKeep
	// bargeInWait: the labels are not in yet and there is time to wait.
	bargeInWait
)

// focusBargeInWait is how long a barge-in with words is held for labels.
func (e *Engine) focusBargeInWait() time.Duration {
	v := e.opts.Cfg.Duplex.FocusBargeInWaitMS
	if v < 0 {
		return 0
	}
	if v == 0 {
		v = 900
	}
	return time.Duration(v) * time.Millisecond
}

// judgeBargeInFocus decides a barge-in the recognizer has made words of,
// from the speaker labels over the sound so far (see Tracker.AttributeOver).
// The caller's voice yields; another voice, or the assistant's own return
// with nobody else in it, keeps the floor; labels not in yet are waited for,
// up to focus_barge_in_wait_ms from the hold's start, after which the words
// decide as they did before. In observe mode the verdict is logged and the
// words decide.
// callerSpeaksOver says whether the caller's own voice, by the labels over
// a sound heard while the assistant holds the floor, amounts to the caller
// speaking: 160 ms of it when the caller is at least as present in the sound
// as everybody else, or 400 ms regardless. The share matters: on the 12:45
// call of 10-25 an utterance another voice opened had 200 ms of the caller
// in 980 ms, was taken up on the 160 ms rule, cut the answer, and 40 ms
// later was let go at the quiet close as mostly another voice's — the caller
// heard the answer stop and nothing follow (ISS-055).
func callerSpeaksOver(a focus.Attribution) bool {
	primaryMS := a.PrimaryMS
	return primaryMS >= 400 || (primaryMS >= 160 && a.Primary >= a.Others)
}

// Do not make a sustained, identified caller wait for the next ASR
// connection. A short acknowledgment alone or an unlabelled sound is
// insufficient. Keep the existing echo and other-speaker vetoes.
func (e *Engine) sustainedCallerBarge() bool {
	h, cur, fs := e.hold, e.asrRun, e.focus
	if h == nil || !h.bargeIn || h.kept || h.words || !e.userOpen || e.ignoring() ||
		fs == nil || !e.focusActs() || e.focusBargeInWait() == 0 || cur == nil || cur.raw != "" ||
		e.vad.VoicedRunMS() < 100 || e.vad.ActiveMS() < 480 {
		return false
	}
	if cur.continuation {
		// ASR may render the same interjection as "啊？" or "啊，行。".
		// Use fresh voiced input since the pause, not punctuation.
		if cur.prefix == "" || e.vad.ActiveMS()-cur.activeAtOpen < 140 {
			return false
		}
	} else if cur.lastText != "" || e.vad.VoicedRunMS() < 240 {
		return false
	}
	return confirmedLongBarge(fs.tracker.AttributeOver(e.utterStartMS, e.inputMS.Load()))
}

func confirmedLongBarge(a focus.Attribution) bool {
	return a.Known && a.Coverage >= 0.65 && a.PrimaryMS >= 400 && a.Primary >= 0.65 && a.Primary > a.Others
}

func (e *Engine) judgeBargeInFocus(text string) bargeInVerdict {
	h, fs := e.hold, e.focus
	if h == nil || fs == nil || e.focusBargeInWait() == 0 {
		return bargeInYield
	}
	now := e.inputMS.Load()
	a := fs.tracker.AttributeOver(e.utterStartMS, now)
	echo := fs.tracker.Echo()
	waited := time.Since(h.started)
	verdict, why := bargeInYield, ""
	primaryMS := a.PrimaryMS
	switch {
	case !a.Known:
		why = "no primary speaker known yet"
	case callerSpeaksOver(a):
		why = "the caller's voice"
	case a.Coverage < 0.6:
		verdict, why = bargeInWait, "labels not in yet"
	case a.VoicedMS == 0:
		verdict, why = bargeInKeep, "nobody but the assistant's own return"
	case a.Others >= e.focusVetoShare() && primaryMS == 0:
		verdict, why = bargeInKeep, "another voice"
	default:
		verdict, why = bargeInWait, "undecided"
	}
	if h.kept {
		// Already let go by: only the caller's own voice changes that.
		if !callerSpeaksOver(a) {
			return bargeInKeep
		}
	} else if verdict == bargeInWait && waited >= e.focusBargeInWait() {
		// Waited out. The words used to decide here as they did before the
		// labels existed — but when the labels are in and say the sound was
		// mostly somebody else's, with less of the caller in it than counts
		// as the caller speaking, the words are that somebody's too. On the
		// 09:43 call of 10-23 a station announcement over the answer was 92%
		// another voice, 100 ms the caller's — 3 points short of the veto
		// share — and the answer was cut on it (ISS-052).
		if a.Known && a.Coverage >= 0.6 && !callerSpeaksOver(a) && a.Others >= 0.5 {
			verdict, why = bargeInKeep, why+"; waited out, mostly another voice"
		} else {
			verdict, why = bargeInYield, why+"; waited out"
		}
	}
	if !h.words {
		h.words = true
		fs.bargeIns++
	}
	if verdict == bargeInWait {
		return bargeInWait
	}
	if h.kept && verdict == bargeInKeep {
		return bargeInKeep // already said so
	}
	e.log.Info("focus: a sound over the answer was judged", "verdict", map[bargeInVerdict]string{bargeInYield: "yield", bargeInKeep: "keep"}[verdict],
		"why", why, "primary_ms", primaryMS, "others_share", round2(a.Others), "voiced_ms", a.VoicedMS,
		"coverage", round2(a.Coverage), "echo_speaker", echo, "waited_ms", waited.Milliseconds(), "text", text,
		"mode", e.opts.Cfg.Duplex.Focus)
	e.deps.Emit(live.FocusEvent{Envelope: live.Envelope{Type: live.ExtFocus}, TurnID: "", BargeIn: true,
		PrimaryShare: round2(a.Primary), OthersShare: round2(a.Others), VoicedMS: a.VoicedMS, Coverage: round2(a.Coverage),
		Primary: fs.tracker.Primary(), AnotherVoice: verdict == bargeInKeep, Vetoed: verdict == bargeInKeep && e.focusActs()})
	if verdict == bargeInKeep {
		if !e.focusActs() {
			// Observing: say what would have happened and cut as before.
			return bargeInYield
		}
		if !h.kept {
			fs.kept++
			h.kept = true
			e.abandonSpeculation("the voice over the answer was not the caller's")
		}
		return bargeInKeep
	}
	return bargeInYield
}

// focusCandidates is how many of the caller's utterances are offered to the
// service as their voice. The service enrols the largest group of them that
// agree with each other (edge/tsv_server.py): whoever picked up is learned
// from the call, and one bad window — the 09:41 call on 10-16 — is outvoted
// rather than ruling the call. A kept profile, when one was loaded, is only
// extended.
const focusCandidates = 6

// enrolFocus offers a target-speaker service an utterance as the caller's
// voice: one the caller made alone — long enough to carry a voice, not
// over the assistant, nothing of the assistant's in it.
func (e *Engine) enrolFocus(startMS, endMS int64, activeMS float64, bargeIn bool) {
	fs := e.focus
	if fs == nil || fs.offered >= focusCandidates {
		return
	}
	en, ok := fs.scorer.(focus.Enroller)
	if !ok {
		return
	}
	if e.uttVerdict == uttIgnored || e.uttVerdict == uttNoted {
		return // the labels already said this one was not the caller's
	}
	// Only the part of the utterance the caller made alone is offered: from
	// the end of the assistant's voice and its echo tail, if they overlap
	// the start. A fast talker answers within the tail of every reply and
	// interrupts the rest; on the 19:25 call of 10-19 (a metro station) no
	// utterance was clean from its first millisecond, the caller was never
	// enrolled, and a station announcement cut an answer that the labels
	// would have kept. The voiced part of the remainder is taken as
	// proportional to its length.
	from := startMS
	if until := fs.tracker.MaskedUntil(startMS, endMS+focusEchoTailMS); until >= 0 {
		if until >= endMS-focusEnrolMinMS {
			return // the assistant's voice reaches into the whole of it
		}
		from = until
		activeMS = activeMS * float64(endMS-from) / float64(endMS-startMS)
	}
	if activeMS < focusEnrolMinMS {
		return
	}
	if err := en.Enrol(from, endMS, e.opts.Cfg.Duplex.FocusProfile); err != nil {
		e.log.Warn("focus: the caller's voice could not be offered", "err", err)
		return
	}
	fs.offered++
	e.log.Info("focus: offering the caller's voice", "from_ms", from, "to_ms", endMS, "voiced_ms", int(activeMS), "trimmed_ms", from-startMS, "barge_in", bargeIn, "offered", fs.offered)
}

// readEnrolments takes the service's answers: a profile found means the
// call is enrolled before the caller has spoken.
func (e *Engine) readEnrolments() {
	fs := e.focus
	en, ok := fs.scorer.(focus.Enroller)
	if !ok {
		return
	}
	for {
		select {
		case a := <-en.Enrolled():
			switch {
			case a.Profile != "" && a.Found:
				if fs.enrolments == 0 {
					fs.enrolments = 1
					fs.enrolledAtMS = e.inputMS.Load()
					fs.tracker.Pin(0)
					e.log.Info("focus: the caller's voice is enrolled from the kept profile", "profile", a.Profile)
				}
			case a.Profile != "":
				e.log.Info("focus: no kept profile; the caller's voice is learned on this call", "profile", a.Profile)
			case a.Rejected:
				e.log.Info("focus: an offered utterance disagreed with the enrolment; not taken", "candidates", a.Candidates)
			default:
				first := fs.enrolments == 0
				fs.enrolments++
				if first {
					fs.enrolledAtMS = e.inputMS.Load()
					fs.tracker.Pin(0)
				}
				e.log.Info("focus: the caller's voice is enrolled", "candidates", a.Candidates, "agreeing", a.Agreeing,
					"tentative", a.Tentative, "voiced_ms", a.VoicedMS, "saved", a.Saved)
			}
		default:
			return
		}
	}
}

// focusActs reports whether verdicts are acted on: veto mode, and an
// enrolment that has not been found wanting.
func (e *Engine) focusActs() bool {
	return e.opts.Cfg.Duplex.Focus == "veto" && (e.focus == nil || !e.focus.distrust)
}

// checkEnrolment is a sanity check on the enrolment, once: when the first
// seconds of voice after it are mostly "not the caller", the enrolment is
// the wrong voice (a television speaking first, a bad window), and acting
// on its labels would ignore the caller. The channel then observes only.
func (e *Engine) checkEnrolment() {
	fs := e.focus
	if fs == nil {
		return
	}
	e.readEnrolments()
	if fs.enrolments == 0 || fs.distrust || fs.checked {
		return
	}
	caller, others := fs.tracker.SpokenSince(fs.enrolledAtMS)
	if caller+others < 8000 {
		return
	}
	fs.checked = true
	if float64(caller)/float64(caller+others) < 0.3 {
		fs.distrust = true
		e.log.Warn("focus: the enrolment does not match what followed; observing only",
			"caller_ms", caller, "others_ms", others)
	}
}

// judgeUtteranceFocus is called on each tick while an utterance is open: is
// the open utterance the caller's? With labels a window behind the audio,
// the answer comes while the words are still arriving — before anything is
// prepared on them. Not the caller's (another voice, or nothing voiced for
// a while though the gate is open) and the utterance is let go by: no
// guess, no turn, no interruption, unless the caller's voice joins in. The
// verdict is logged either way; only veto mode acts on it.
func (e *Engine) judgeUtteranceFocus() {
	fs := e.focus
	if fs == nil {
		return
	}
	e.checkEnrolment()
	if !e.userOpen || e.uttVerdict == uttCaller {
		return
	}
	now := e.inputMS.Load()
	to := fs.tracker.LabelledTo()
	if to > now {
		to = now
	}
	span := to - e.utterStartMS
	if span < 300 {
		return
	}
	a := fs.tracker.AttributeOver(e.utterStartMS, to)
	if !a.Known {
		return
	}
	primaryMS := a.PrimaryMS
	switch {
	case primaryMS >= 160 && (!e.speaking.Load() || e.uttVerdict != uttIgnored || callerSpeaksOver(a)):
		if e.uttVerdict == uttIgnored {
			if e.uttQuietIgnored {
				// Wait for the final span before reconsidering a quiet-close veto.
				return
			}
			e.log.Info("focus: the caller's voice joined the utterance; taking it up", "primary_ms", primaryMS, "span_ms", span)
			e.stopIgnoring()
		}
		e.uttVerdict = uttCaller
	case e.uttVerdict == uttIgnored || e.uttVerdict == uttNoted:
		// Still not the caller's.
	case a.VoicedMS >= e.focusMinVoicedMS() && a.Others >= e.focusVetoShare() && primaryMS == 0:
		e.ignoreUtterance("another voice", a, span)
	case a.VoicedMS == 0 && span >= 800:
		e.ignoreUtterance("nothing voiced", a, span)
	}
}

// maybeCloseOnCallerQuiet is the third way a turn ends, after the detector's
// pause and the settled close: the caller's own voice has been absent, by
// the labels, for duplex.focus_quiet_close_ms while the gate stayed open on
// sound that is not theirs. On the 09:37 call of 10-19 a noisy room kept
// one utterance open for nine seconds (half its voiced time another
// source's), the recognizer kept making words of the noise so the settled
// close never saw them stand still, and the caller waited 1.5 s for an
// answer the engine had ready in 625. The labels lag the audio by tens of
// milliseconds here (a target-speaker service), so the pause is judged on
// the labelled range only.
// quietCloseIgnoreShare is the caller's share of the voiced time below which
// an utterance is let go at the quiet close as another voice's (ISS-053: 0.08
// on a station announcement; ISS-058: 0.27 and 0.44 were the caller alone).
const quietCloseIgnoreShare = 0.25

func (e *Engine) maybeCloseOnCallerQuiet() {
	fs := e.focus
	quiet := int64(e.opts.Cfg.Duplex.FocusQuietCloseMS)
	if fs == nil || quiet <= 0 || !e.focusActs() || !e.userOpen || e.uttVerdict != uttCaller || e.muted || e.hold != nil {
		return
	}
	to := fs.tracker.LabelledTo()
	if now := e.inputMS.Load(); to > now {
		to = now
	}
	since := to - quiet
	if since < e.utterStartMS {
		return
	}
	primaryMS, othersMS := fs.tracker.SpokenSince(since)
	if primaryMS > 0 {
		return
	}
	// "Though the line has not": the close needs evidence that something
	// other than the caller is keeping the gate open. The labels are that
	// evidence; the caller's silence alone is not. Without this, a caller who
	// paused mid-thought on a quiet line (given patient_silence_ms by semantic
	// endpointing) had their turn taken at focus_quiet_close_ms regardless —
	// 7 of a call's 8 turns on 10-21, others_ms=0 on every one — and a caller
	// talking over the assistant was cut off at the same mark, because the
	// masked echo window made their own voice count for nothing.
	// And the evidence must amount to something: 100 ms of another voice's
	// labels in a 420 ms window is a flicker, not a line that is not quiet. On
	// the 12:45 call of 10-25 that flicker closed a caller's question in the
	// pause before its second half; the half was answered, the answer was cut
	// by the rest of the sentence, and the rest was answered as a sentence of
	// its own (ISS-056). The other voice has to fill half the window.
	if othersMS < quiet/2 {
		return
	}
	// And the turn it takes must be the caller's. An utterance another voice
	// opened and the caller joined for a moment (200 ms of 2.6 s on the 09:43
	// call of 10-23, a station announcement) has a transcript that is mostly
	// the other voice's words; answered, the model read seven garbled
	// characters as a refusal and hung up (ISS-053). Mostly not the caller's:
	// let it go by, as an utterance judged another voice's is.
	// "Mostly" means nearly all: on the 09:04 call of 10-26, alone on a quiet
	// line, two of the owner's own utterances were labelled 27% and 44% theirs
	// and dropped here, unanswered, until "能听到吗" (ISS-058). An utterance
	// with a quarter or more of the caller's voice in it is answered; the
	// cost of answering a stray sound is a sentence, the cost of ignoring a
	// question is the call.
	if a := fs.tracker.AttributeOver(e.utterStartMS, to); a.Known && a.Coverage >= 0.6 && a.VoicedMS > 0 && a.Primary < quietCloseIgnoreShare {
		e.uttQuietIgnored = true
		e.ignoreUtterance("mostly another voice at the quiet close", a, to-e.utterStartMS)
		return
	}
	e.log.Info("listen: the caller's voice has been quiet though the line has not; taking the turn",
		"caller_quiet_ms", quiet, "others_ms", othersMS, "labelled_to_ms", to, "now_ms", e.inputMS.Load(),
		"line_silence_ms", int(e.vad.TrailingSilenceMS()), "noise_floor_db", round1(e.vad.NoiseFloorDB()))
	stop := e.vad.Stop()
	if stop.Kind != audio.DecisionStopped {
		return
	}
	stop.SilenceMS = float64(quiet)
	fs.quietCloses++
	e.handleDecision(stop)
}

type uttVerdict int

const (
	uttUnjudged uttVerdict = iota
	uttCaller
	uttIgnored
	// uttNoted: judged not the caller's and logged, with nothing acted on
	// (observe mode, or a distrusted enrolment).
	uttNoted
)

func (e *Engine) ignoreUtterance(why string, a focus.Attribution, span int64) {
	fs := e.focus
	fs.ignored++
	mode := e.opts.Cfg.Duplex.Focus
	e.log.Info("focus: the open utterance is not the caller's", "why", why, "others_share", round2(a.Others),
		"voiced_ms", a.VoicedMS, "span_ms", span, "coverage", round2(a.Coverage), "mode", mode,
		"acting", e.focusActs())
	e.deps.Emit(live.FocusEvent{Envelope: live.Envelope{Type: live.ExtFocus}, Utterance: true,
		PrimaryShare: round2(a.Primary), OthersShare: round2(a.Others), VoicedMS: a.VoicedMS, Coverage: round2(a.Coverage),
		Primary: fs.tracker.Primary(), AnotherVoice: true, Vetoed: e.focusActs()})
	if !e.focusActs() {
		e.uttVerdict = uttNoted
		return
	}
	e.uttVerdict = uttIgnored
	if e.hold != nil && !e.hold.kept {
		fs.kept++
		e.hold.kept = true
		e.hold.words = true
	}
	e.abandonSpeculation("the utterance is not the caller's")
}

// ignoring reports whether the open utterance is being let go by.
func (e *Engine) ignoring() bool { return e.uttVerdict == uttIgnored }

func (e *Engine) stopIgnoring() {
	e.uttVerdict = uttUnjudged
	if e.hold != nil && e.hold.kept {
		e.releaseHold("the caller's voice joined in")
	}
}
