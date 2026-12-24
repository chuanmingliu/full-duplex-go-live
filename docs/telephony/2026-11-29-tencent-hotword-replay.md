# Tencent ASR vehicle-insurance hotword replay

On November 29, 2026, the 27-term list changed 6 of 29 paired caller clips. In the first pass it corrected three full coverage-name occurrences across two terms, 三者险 and 座位险. One of those clips also gained an adjacent typo, 大家 → 答家. Two other clips partially recovered a term, and one ordinary closing lost the journal-supported particle 吧. The other 23 returned identical text. No overall character-error rate was estimated from this targeted sample.

Three clips were replayed again with the arm order reversed. The 三周险 → 三者险 fix, 大家 → 答家 typo and omission of 吧 all recurred. On the repeated 座位险 clip the baseline also got the coverage name right, so that individual gain varied between passes.

## Paired results

Clip numbers follow replay order and match the shorthand tuning report. The table gives the words relevant to each judgment. “Same” means the complete returned strings matched, including punctuation.

| Clip | Baseline | With 27 hotwords | Judgment |
|---|---|---|---|
| 01 | 三者险 | Same | Baseline already resolved the archived 三折线. |
| 02 | 三周险 | 三者险 | Fixed coverage name. The caller was asking for a quote on third-party liability coverage. The reverse-order repeat reproduced the same change. |
| 03 | 大家一般作业险 | 答家一般座位险 | Mixed. Fixed the coverage name and introduced the neighboring spelling 答家. On repeat, both arms got 座位险. The second baseline also used 买得多 and the hotword arm used 买的多. |
| 04 | 医保外用药 | Same | Baseline already resolved the archived 医保呗，用药. |
| 05 | 作弊险 | 座位险 | Fixed coverage name. Both arms also preserved 医保外用药. |
| 06 | 三折屏 … 三者险 | 三者屏 … 三者险 | Partial. The first mention still ends in 屏. The repeated coverage name and 四百万 were correct in both arms. |
| 07 | 多少钱 | Same | Short price question preserved. |
| 08 | 加成 | Same | Missed the likely shorthand 驾乘. The preceding caller turn named 驾乘险. |
| 09 | 最低报价 | Same | Baseline already resolved 保价. |
| 10 | 最低报价 | Same | Baseline already resolved a second 保价 occurrence. |
| 11 | 去年保费多少 | Same | Both arms favored 保费 in a price discussion. The journal and SenseVoice wrote 报废. |
| 12 | 车损先不动 | Same | Preserved the word boundary between 车损 and 先. |
| 13 | 三者现在是多少 | Same | Preserved 现在 following 三者. |
| 14 | 医保备案 | 医保外案 | Partial. Recovered 医保外 in a shared-limit discussion. The spoken ending is uncertain. |
| 15 | 直接报个价 | Same | Preserved the caller's quote request. |
| 16 | 共享保额 | Same | The baseline already recognized the full term. |
| 17 | 新能源车现在 … 电池险 | Same | Preserved 车现在 and the separate battery-coverage term. |
| 18 | 加成 | Same | Missed likely 驾乘 a second time. The preceding turn offered 驾乘险. |
| 19 | 三者险保 | Same | Coverage name recognized. The trailing 保 is unverified. |
| 20 | 再唠车险 | Same | Preserved conversational wording. |
| 21 | 宠物险 | Same | Preserved an off-list insurance product. |
| 22 | 司机乘客险 | Same | Preserved the caller's informal coverage name. |
| 23 | 贡献 | Same | Both missed standalone 共享. Both the journal and SenseVoice have 共享, and the surrounding discussion concerned shared coverage. |
| 24 | 二十万 | Same | Preserved the spoken amount. |
| 25 | 那算了吧 | 那算了 | Dropped the journal-supported particle 吧 in an ordinary closing. SenseVoice also omitted the particle, so the spoken reference is less certain. The omission recurred in the reverse-order repeat. |
| 26 | 三者的医保外用药 | Same | Preserved the coverage qualifier and product name. |
| 27 | 车损险 | Same | Preserved the coverage name. |
| 28 | 接着说吧 | Same | Preserved an ordinary instruction and its final particle. |
| 29 | 先别着急点 | Same | Preserved an ordinary imperative. |

## Method

- Selected 29 caller excerpts from 17 ended, audio-backed outbound journal records. Each arm received 88.23 seconds of 16 kHz mono PCM16. Selection covered previously suspected mistakes, already-correct terms, near-homophones, monetary amounts and ordinary conversation.
- Used Tencent WebSocket V2 with `16k_zh_en_2.0`, `needvad=0` and `convert_num_mode=0`. Both arms used identical signed recognition options except for the temporary hotword list and per-request identifiers/timestamps. Tencent listed zero registered hotword tables. The original GoLive engine `16k_zh` returned code `4004` (resource package exhausted) on the initial probe.
- Used fresh sessions for each clip, alternated which arm ran first and verified identical PCM hashes across both arms. The reference used the archived caller transcript, adjacent turns and unprompted local SenseVoice output. Homophone spelling and ambiguous suffixes sometimes require context. These are contextual judgments without human-labeled verbatim references.
- Across the main run and repeat checks, 6 recognition starts was the maximum in any rolling 60 seconds. One stream was open at a time, with at least 10.15 seconds between starts and real-time audio pacing. The main run used 59 attempts for 58 successful arms. The repeat checks used 6 attempts. Tencent V2 documents a default of 50 concurrent streams and gives no numeric RPM quota. [Tencent V2 documentation](https://cloud.tencent.com/document/product/1093/131127)
- Tested hotword parameter SHA-256 (UTF-8 value excluding final newline): `0deb9d3593f65c9d64f0d15d633a01045d23f3c56c6f531ad52a1dabe661f96b`. [Tested parameter](../../configs/asr/vehicle-insurance-hotword-list.txt)
