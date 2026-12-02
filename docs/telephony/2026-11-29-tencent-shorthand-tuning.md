# Tencent ASR shorthand tuning

On the 29 original caller clips, the tuned list recovered both shorthand 驾乘 mentions and the standalone 共享 mention. All three improvements reproduced on repeat. It also returned 大家 on both passes where the current list returned 答家 twice. The tuned list preserved the journal-supported closing particle 吧 on both passes. The current list preserved it on the first pass and dropped it on the second.

One other clip changed. On the first mention of 三者险, the current arm produced 三者屏 and the tuned arm produced 三折屏. On repeat both arms produced 三者屏. The second mention and the amount 四百万 stayed correct. The remaining 24 full transcripts were identical on the main pass. The sample does not establish the false-positive rate when a caller genuinely means 加成 or 贡献.

## Candidate selection

The current 27-term list contains 驾乘 at weight 8 and 共享保额 at weight 7. The tuned list raises 驾乘 to 11 and adds 共享 at 11, 这个驾乘 at 11 and 要是共享 at 9. The phrases fit wording heard in this sample. The pilot and the full comparison use the same target clips, so recognition on new phrasing remains unmeasured.

| Candidate | 驾乘, first clip | 驾乘, second clip | Standalone 共享 |
|---|---|---|---|
| Both standalone words at 11 | 驾乘 | 加成 | 贡献 |
| Both standalone words at 100 | 驾乘 | 加成 | 贡献 |
| Standalone words at 11, both cue phrases at 11 | 驾乘 | 驾乘 | 共享 |
| Standalone words at 11, both cue phrases at 9 | 驾乘 | 加成 | 共享 |
| Selected weights, 这个驾乘 at 11 and 要是共享 at 9 | 驾乘 | 驾乘 | 共享 |

## All 29 paired clips

Clip numbers match the original replay report. “Identical” compares the full returned text including punctuation. Rows with differences show the relevant wording.

| Clip | Current list | Tuned list |
|---|---|---|
| 01 | Identical | Identical |
| 02 | Identical | Identical |
| 03 | 答家一般座位险 | 大家一般座位险 |
| 04 | Identical | Identical |
| 05 | Identical | Identical |
| 06 | 三者屏 … 三者险 | 三折屏 … 三者险 |
| 07 | Identical | Identical |
| 08 | 加成 | 驾乘 |
| 09 | Identical | Identical |
| 10 | Identical | Identical |
| 11 | Identical | Identical |
| 12 | Identical | Identical |
| 13 | Identical | Identical |
| 14 | Identical | Identical |
| 15 | Identical | Identical |
| 16 | Identical | Identical |
| 17 | Identical | Identical |
| 18 | 加成 | 驾乘 |
| 19 | Identical | Identical |
| 20 | Identical | Identical |
| 21 | Identical | Identical |
| 22 | Identical | Identical |
| 23 | 贡献 | 共享 |
| 24 | Identical | Identical |
| 25 | 那算了吧 | 那算了吧 |
| 26 | Identical | Identical |
| 27 | Identical | Identical |
| 28 | Identical | Identical |
| 29 | Identical | Identical |

## Repeat checks

| Clip | Current list | Tuned list |
|---|---|---|
| 08 | 加成 | 驾乘 |
| 18 | 加成 | 驾乘 |
| 23 | 贡献 | 共享 |
| 03 | 答家一般座位险 | 大家一般座位险 |
| 25 | 那算了 | 那算了吧 |
| 06 | 三者屏 … 三者险 | 三者屏 … 三者险 |

## Replay settings

- Rebuilt the same 88.23 seconds of caller-only PCM16 from 17 archived calls using the earlier crop rules. Checked the recovered start and end times against the saved time ranges for all 29 clips. Both arms and repeats received identical audio bytes per clip.
- Sent each clip in real time through a fresh Tencent V2 WebSocket session using `16k_zh_en_2.0`, `needvad=0` and `convert_num_mode=0`. The current arm was replayed fresh. Its three pilot responses were reused for the same clips in the comparison. Alternated arm order on the remaining clips. Reversed the order on the 答家, 吧, repeated 三者险 and standalone 共享 checks. Both 驾乘 target repeats ran current then tuned. References are the contextual judgments from the [original replay](2026-11-29-tencent-hotword-replay.md).
- The main comparison produced 58 successful results, the repeat checks 12, and the exploratory candidates 12. There were 2 failed recognition attempts. The separate local Go service-engine smoke test used one additional request. The maximum observed starts in any rolling minute was 6, with one open stream and at least 10.20 seconds between starts.
- 24 of 29 full transcripts matched exactly. 5 had differences after removing punctuation. [Tuned console file](../../configs/asr/vehicle-insurance-tuned-hotwords.txt) · [Tuned WebSocket parameter](../../configs/asr/vehicle-insurance-tuned-hotword-list.txt). Parameter SHA-256 excluding the final newline: `791beaf61a504cf5b4206b4ffe44f702d1246b6b2ef08e0980029585109ae169`.
