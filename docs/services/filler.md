# Generated turn openers

In **Panel → Configs → filler-service**, set `enabled` to `true` and save a prompt. Each new session reads the saved version independently of `backchannel-service`. The initial value is `false`. The prompt should ask for a brief, speakable opener. Returning `SILENCE` lets the substantive reply start on its own.

GoLive prepares the phrase from partial recognition and recent conversation on the side TTS connection. An in-flight request continues through ASR revisions within its utterance. The engine checks the returned words against the latest transcript before playback. A completed neutral acknowledgment such as “听到了” can survive appended or rewritten ASR words within the same utterance. A phrase that refers to a selection or amount needs a matching final hypothesis.

If AI listener audio played during this utterance and its last frame ended within 350 ms of opener selection, GoLive skips the opener for that turn, including a later ordinary release after early selection.

At the turn boundary, the first playable PCM chunk is sufficient to select the generated opener. The turn's player takes ownership of the remaining chunks so the main reply follows in order. If the candidate is stale, late, expired or fails before playback, GoLive immediately selects its normal cached opener. When the main audio is already ready, it takes the floor. If synthesis stalls after playback has begun, the player yields to the main reply. As with template-only mode, a cold phrase cache can produce a direct main reply.

The backchannel timeline carries opener events with `role=opener`. Use `item_id` for the generated candidate and `turn_id` to join its release and playback to the main turn. Native output PCM events carry `opener_source` (`generated` or `template`) for the opener frames. The simulator uses those frames to distinguish opener playback from the first main-answer audio.

## Early release

The engine profile can set `duplex.filler_early_release_ms` to a positive quiet interval. The live phone profile uses 220 ms and retains its 120 ms ASR early-final setting. If the final arrives before 220 ms, the engine holds it while listening for resumed speech. With the filler service enabled, GoLive asks ASR to finalize the audio up to that pause and keeps listening on a continuation stream. Early playback requires an actual ASR final, a complete request, continued quiet, and a free playback track. A complete amount instruction such as “配个二十万” qualifies. A coverage name such as “司机乘客医保外” follows the ordinary turn boundary. The normal turn decision still controls the main reply and tool calls. A zero value uses the ordinary turn-end opener timing.
