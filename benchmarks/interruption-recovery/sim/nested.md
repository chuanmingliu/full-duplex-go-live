# Consecutive interruptions during quotation

Use the ThinkPad's native GoLive simulator. Each fixture waits 2,700 ms before an ordinary reply. Scripted questions require live assistant speech. Only one phrase trigger is supported by the installed patient receiver. Timed triggers count from connection and can be skipped when the speaker has stopped.

| Fixture | Opening | Scripted interruptions |
|---|---|---|
| [nested-quote](nested-quote.json) | Quote and coverage comparison | At 19.5 s ask for a coverage limit example. On hearing 保额 ask whether compulsory insurance is required. |
| [nested-three](nested-three.json) | Same | At 19.5 s ask 保额是什么？ At 22.9 s ask 免赔额呢？ On hearing 免赔 ask 交强险要买吗？ |
| [nested-burst](nested-burst.json) | Same | Repeat the three interruptions, then at 33.1 s interrupt a resumption to ask 那理赔是什么意思？ Confirm the fourth cut belongs to a resumed turn in the trace. |
| [nested-comparison](nested-comparison.json) | Coverage comparison | On hearing 车损险 ask for the quote and definition. At 20.9 s ask whether compulsory insurance is required. Only the second interruption should overlap the calculation in this variant. |

## Run one trial

On the ThinkPad, put one JSON file in a fresh private directory under
`~/golive-releases/direct-1212`. Run the following in that directory only
after confirming the intended engine build, idle engine and idle simulator.
The existing capture script verifies the receiver voice, reserves one run
and invokes `phone-brain.sh call sim` with its receipt. Never retry an uncertain dial.

```sh
set -eu
umask 077
python3 - <<'PY'
from pathlib import Path
import hashlib, json
scenario, = Path(".").glob("nested-*.json")
raw = scenario.read_bytes()
assert scenario.stem == json.loads(raw)["id"]
with Path("plan.json").open("x") as f:
    json.dump([dict(scenario=scenario.stem, trial=1, take="trial",
                    config_sha256=hashlib.sha256(raw).hexdigest())], f)
PY
sed 's/for _ in range(90):/for _ in range(205):/' ../reconcile.py > capture.py
scripts=/tmp/duplex-matched.bqqsVZ/anchored-pair/scripts
if [ ! -x "$scripts/phone-brain.sh" ]; then scripts=~/golive-telephony/scripts; fi
python3 -u capture.py . --scripts "$scripts"
```

## Score the recording

1. Check every scripted action in `trial/report.json` for started and completed playback on the same turn. Flag skipped, out-of-order or incomplete actions. Check `trial/audio.wav` for actual overlap and `trial/journal.json` for the interrupted assistant text. Distinguish interruptions before, during and after the pricing task using its submission and completion timestamps in the archived session log.
2. Listen for an answer to the latest question first. Each unfinished question or example and the interrupted coverage comparison must then be completed without another request. Check the spoken price against the tool result and verify a ready callback waits for foreground answers. Preserve failures, silence and missed triggers as separate outcomes.
3. Report times relative to caller speech end for the first substantive reply, the first words completing each unfinished point and the price. Pool measured, nontruncated journal `duplex_turn_timing.first_content_ms` for nearest-rank p95. Report interrupted and missing measurements separately. An opener alone earns no credit for a completed answer.

Run `python3 nested_score.py /path/to/capture1 /path/to/capture2` with the
directories containing the plans. On the ThinkPad the scorer reads the
archived session log and verifies its SHA-256. Copied captures can include
a filtered JSON list of that session's log events in `events.json`. Save
`sim-brain.sh transcript RUN_ID` as `receiver.json` for independent checks
of the actual words in the recording. The scorer checks the receiver identity
if this file exists. Times in the output use the call journal start as zero.
The receiver transcript uses a different clock and can contain partial ASR
hypotheses. Do not use its text timestamps for latency.

A script passing `all_triggered` means the caller played every interruption
in order. A cut of an already resumed turn also requires a nonempty
`interrupted_resumptions` and a subsequent attempt completing the same point.
Check the timeline and recording for semantic correctness. Multiple captures
are pooled by reply, so use separate runs for different engine builds.

## Measuring a combined recovery

The fourth interruption should cut a recovery after the assistant has started
speaking again. Check each `turn: obligation spoken` record by its original
`source`. Several sources can share one playback turn. If the caller cuts
between clauses, only the clauses already heard should be retired. Listen for
the newest answer, the remaining facts, then the callback. A fully heard
definition needs no replay just to finish an unsolicited example.

`summary.quote` separates the time the tool took from the time the caller
waited after it finished. Check for a single submission and delivery. Compare
`ready_to_dispatch_ms`, `ready_to_callback_ms` and
`ready_to_amount_segment_ms` on the same script. The last metric marks the
start of the playback segment containing the returned total. A spoken lead-in
can precede the first digit. Verify the amount on the recording, especially
if the caller interrupted the price. Also compare the time from the last
question's end to the amount segment, since tool duration varies by run.
Keep callback delays separate from conversational first-content p95.

## Repeating the four-interruption latency test

Use the same `nested-burst.json` recording plan for every run. Its SHA-256
is `4b4bb05c6d7d8156c34ba498ce6c86da0b54142796822a1f137c36dbc4f2d2f7`.
Leave caller patience at 2,700 ms, the time limit at 300 seconds, and the
quotation simulator's production delay unchanged. Preserve the existing
voice, prompt, and eight-request limit. To compare request spacing, vary
only `llm_hedge_after_ms` in the isolated simulator profile. Confirm the
resolved value on the running process before calling.

For each of the four actions, check the caller recording and a distinct
interrupted playback owner with positive played time. Keep a skipped
action or a question arriving at a natural end in the report. Record a
separate result for trials that actually cut four replies.

Check the audio before and after the last interruption. A partial definition
can restart, but a completed definition or a separately spoken half of a
comparison should stay closed. A request to hear something again is different
from spontaneous repetition. Check how a cut during trailing silence compares
with a cut mid-word. Run the playback regression tests with

```sh
go test -race ./internal/duplex -run 'Test(Combined|PendingTail|FinalAnswer|PhoneReply)'
```

Pool individual completed first-content times and use nearest-rank p95.
Report missing answers, incomplete topic fragments, and incorrect replies
alongside the raw latency distribution. Also report the full distribution
including interrupted turns. Do not mix builds in the same score. For an
already returned quote, measure callback onset from dispatch after the
remaining foreground speech. Verify the amount against the recording even
when the service lacks a readout timestamp.

### When a caller finishes a question after a short pause

Also review the free conversation after the scripted burst. If the caller
adds a short alternative such as “还是按的？” to “杯盖是拧开的？”, check
that one answer covers both halves. A cut in that answer must retain the
whole question. Check that the earlier unrelated queue entries survive.
Independently worded questions still need their own answers. The focused
regressions run with `go test -race ./internal/duplex -run TestObligationSplitQuestion`.

### One pending definition

Cut the caller’s follow-up “真空呢？” after Xiaocui starts a short
definition. Ask another, independent question. When that is answered,
check that the pending definition plays once and that the earlier
comparison stays closed. A definition that was cut mid-phrase may restart.
The standalone playback check runs with
`go test -race ./internal/duplex -run TestInterruptedDefinition`.
It uses mock synthesis and does not supply a latency sample.

Keep ASR failures with zero caller turns in the run log. Treat the p95 of
an empty sample as unavailable. For any replay with synthetic recognition,
report the input method and separate its timings from native simulator
calls. A timestamp-driven interruption does not test whether the caller
recognized the intended word.
