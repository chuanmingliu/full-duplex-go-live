"""Score verified GoLive captures. Check speech content against receiver audio."""
import argparse
import datetime as dt
import hashlib
import json
import math
import re
import shlex
import statistics
import wave
from pathlib import Path


def archive_events(journal):
    """Read the single session from the verified call archive on the simulator host."""
    archive = Path(journal["archive"]["dir"])
    manifest = json.loads((archive / "manifest.json").read_text())
    raw = (archive / "golive.log").read_bytes()
    if hashlib.sha256(raw).hexdigest() != manifest["files"]["golive.log"]["sha256"]:
        raise ValueError("archive log hash mismatch")
    session = journal["call"]["session"]
    events = []
    for line in raw.decode().splitlines():
        if session not in line:
            continue
        try:
            event = dict(field.split("=", 1) for field in shlex.split(line) if "=" in field)
        except ValueError:
            continue
        if event.get("session") == session:
            events.append(event)
    return events


def stats(values):
    if not values:
        return {"n": 0}
    return dict(n=len(values), p50=statistics.median(values),
                p95=sorted(values)[math.ceil(.95 * len(values)) - 1],
                max=max(values), under1200=sum(v < 1200 for v in values))


def actions_played(expected, outcomes):
    # A completed script action is evidence of caller playback only. Check
    # separately that the assistant's interrupted turn owned a resumption.
    played = [a for a in outcomes if a["result"] != "requested"]
    if len(played) != 2 * len(expected):
        return False
    for i, name in enumerate(expected):
        start, end = played[2*i:2*i+2]
        if not (start["id"] == name == end["id"]
                and start["result"] == "started" and end["result"] == "completed"
                and start.get("turn_id") and start["turn_id"] == end.get("turn_id")
                and start["at_ms"] < end["at_ms"]):
            return False
    return True


def amount_segments(segments, total, *, uncertain_tail=False):
    """Yield the starting segment time of each fully played amount in one turn."""
    if not isinstance(total, (int, float)) or not math.isfinite(total):
        return
    # Integer RMB can be read as digits or Mandarin numerals.
    patterns = [rf"(?<![\d.]){re.escape(str(total))}(?![\d.])"]
    if 0 < total < 100000000 and int(total) == total:
        def group(n):
            words = ""
            for digit, unit in zip(f"{n:04d}", ("千", "百", "十", "")):
                if digit != "0":
                    words += "零一二三四五六七八九"[int(digit)] + unit
                elif words and not words.endswith("零"):
                    words += "零"
            return words.rstrip("零")

        high, low = divmod(int(total), 10000)
        words = (group(high) + "万" if high else "") + ("零" if high and 0 < low < 1000 else "") + group(low)
        if words.startswith("一十"):
            words = words[1:]
        numerals = "零一二三四五六七八九十百千万亿"
        patterns.append(rf"(?<![{numerals}]){words}(?![{numerals}])")
        patterns[0] = rf"(?<![\d.]){int(total)}(?![\d.])"
    texts = [re.sub(r"[,，\s]", "", s["text"]).replace("两", "二") for s in segments]
    joined = "".join(texts)
    # Keep the partial segment in the search to avoid matching a prefix of
    # a longer number, but never credit words from that segment.
    limit = len(joined) - (len(texts[-1]) if uncertain_tail and texts else 0)
    for match in re.finditer("|".join(patterns), joined):
        if match.end() > limit:
            break
        pos = match.start()
        for segment, text in zip(segments, texts):
            if pos < len(text):
                yield segment["at_s"]
                break
            pos -= len(text)


RESUME_TOTAL = "tools: resuming interrupted quote total"
QUOTE_PROGRESS = "quote: delivery progress"


def quote_playback(call, timeline, turn, total, *, resumed):
    # Each owner has its own playback clock and cut. Never join partial
    # figures across a question, a restart or a different quotation.
    events = [e for e in timeline if e.get("turn") == turn]
    cut = min((e["at_s"] for e in events if e["msg"] == "speak: turn truncated"), default=None)
    truncated = cut is not None or any(t["turn"] == turn and t["truncated"]
                                       for t in call.get("duplex_turn_timing") or [])
    if truncated and cut is None:
        return None, True, []
    segments = sorted((e for e in events if e["msg"] == "transcript: assistant segment started"
                       and e.get("text") and (cut is None or e["at_s"] < cut)), key=lambda e: e["at_s"])
    # Historical captures omit completion events. Preserve the original
    # callback metric, but require positive proof for a new resume's tail.
    finished = any(e["msg"] == "speak: turn complete" for e in events)
    uncertain = truncated or (resumed and not finished)
    times = list(amount_segments(segments, total, uncertain_tail=uncertain))
    return segments[0]["at_s"] if segments else None, truncated, times


def confirms_total(event):
    if event.get("reason") != "total_played":
        return False
    # Coverage can still be outstanding after the entire price was heard.
    if event.get("status") == "complete":
        return True
    remaining = str(event.get("coverage_remaining", ""))
    return event.get("status") == "interrupted" and re.fullmatch(r"[1-9][0-9]*", remaining) is not None


def quote_summary(call, timeline):
    tasks = [e for e in call.get("quotation") or [] if e.get("tool") == "quote_total"]
    requests = [e for e in tasks if e["kind"] == "asked"]
    request = next(iter(requests), {})
    task = request.get("task")
    linked = [e for e in tasks if task and e.get("task") == task]
    result = next((e for e in linked if e["kind"] == "quote"), {})
    dispatch = next((e for e in linked if e["kind"] == "delivered"), {})
    turn = next((e.get("turn") for e in timeline if task and e.get("task") == task
                 and e["msg"].startswith("tools: delivering")), None)
    resumes = list(dict.fromkeys(e["turn"] for e in timeline
                                if task and e["msg"] == RESUME_TOTAL and e.get("task") == task
                                and e.get("turn") and e["turn"] != turn))
    # A follow-up answer may finish the quote without a scripted resume.
    # The task's total_played event links that turn, not the number alone.
    cut_at = min((e["at_s"] for e in timeline if turn and e.get("turn") == turn
                  and e["msg"] == "speak: turn truncated"), default=None)
    confirmations = {e["turn"]: e["at_s"] for e in timeline
                     if cut_at is not None and e["msg"] == QUOTE_PROGRESS and e.get("task") == task
                     and confirms_total(e)
                     and e.get("turn") and e["turn"] != turn and e["turn"] not in resumes}
    inline = []
    callback, truncated, amounts = None, False, []
    for owner in ([turn] if turn else []) + resumes + list(confirmations):
        start, cut, times = quote_playback(call, timeline, owner, result.get("total"),
                                          resumed=owner != turn)
        if owner == turn:
            callback = start
        elif owner in confirmations:
            if cut or not times or start < cut_at:
                continue
            if not any(e["msg"] == "speak: turn complete" and e.get("turn") == owner
                       and times[-1] <= e["at_s"] <= confirmations[owner] for e in timeline):
                continue
            inline.append(owner)
        truncated |= cut
        amounts.extend((at, owner) for at in times)
    amount_at, amount_turn = min(amounts, default=(None, None))
    q = dict(task=task, submitted_s=request.get("t_s"), ready_s=result.get("t_s"),
             dispatch_s=dispatch.get("t_s"), callback_s=callback,
             total=result.get("total"), amount_segment_s=amount_at,
             amount_turn=amount_turn, amount_playbacks=len(amounts), resume_turns=resumes,
             inline_turns=inline,
             amount_status=("segment_played" if amount_at is not None else "unverified_cut"
                            if truncated else "unverified" if task else "not_requested"),
             submissions=len(requests), deliveries=sum(e["kind"] == "delivered" for e in tasks))
    for name in ("dispatch", "callback", "amount_segment"):
        at = q[name + "_s"]
        q[f"ready_to_{name}_ms"] = (round(1000 * (at - q["ready_s"]))
                                    if at is not None and q["ready_s"] is not None else None)
    # The tool measures its dispatch delay before the journal rounds timestamps.
    if result and dispatch.get("waited_ms") is not None:
        q["ready_to_dispatch_ms"] = dispatch["waited_ms"]
    return q


def score(folder):
    def read(name):
        return json.loads((folder / name).read_text())

    plan, = read("plan.json")
    scenario = folder / (plan["scenario"] + ".json")
    if hashlib.sha256(scenario.read_bytes()).hexdigest() != plan["config_sha256"]:
        raise ValueError("scenario hash mismatch")
    trial = Path(plan["take"])
    journal = read(trial / "journal.json")
    call = journal["call"]
    receipt = read(trial / "complete.json")
    report = read(trial / "report.json")
    if (call["id"] != receipt["call_id"] or receipt["run_id"] != report["run_id"]
            or report["scenario_id"] != plan["scenario"]):
        raise ValueError("wrong call or scenario")
    if (folder / "receiver.json").exists():
        receiver = read("receiver.json")
        if any(receiver[k] != report[k] for k in ("run_id", "prompt_hash", "scenario_hash")):
            raise ValueError("wrong receiver transcript")
    audio = folder / trial / "audio.wav"
    if hashlib.sha256(audio.read_bytes()).hexdigest() != receipt["audio_sha256"]:
        raise ValueError("audio hash mismatch")
    with wave.open(str(audio)) as f:
        if f.getnchannels() != 2 or not f.getnframes():
            raise ValueError("missing stereo recording")

    actions = [a["id"] for a in json.loads(scenario.read_text())["actions"] if a["kind"] == "speak"]
    outcomes = report["action_outcomes"]
    completed = [a["id"] for a in outcomes if a["result"] == "completed"]
    ts = call["duplex_turn_timing"] or []
    measured = [t for t in ts if t["first_content_ms"] is not None and not t["content_absent"]]
    ms = [t["first_content_ms"] for t in measured if not t["truncated"]]
    cuts = [t["first_content_ms"] for t in measured if t["truncated"]]
    zero = dt.datetime.fromisoformat(call["started_at"])
    timeline = []
    resumed, interrupted, finished = {}, [], []
    events = read("events.json") if (folder / "events.json").exists() else archive_events(journal)
    for event in events:
        key = event.get("msg", "")
        if not key.startswith(("turn: obligation", "tools: task submitted", "tools: task done",
                               "tools: delivering", RESUME_TOTAL, QUOTE_PROGRESS, "speak: turn truncated",
                               "speak: turn complete", "transcript: assistant segment started")):
            continue
        t = dt.datetime.fromisoformat(event.get("play_at", event["time"]))
        timeline.append(dict(at_s=round((t-zero).total_seconds(), 3),
                             **{k: event[k] for k in ("msg", "turn", "source", "depth", "task", "text",
                                                      "waited_for_gap_ms", "status", "reason",
                                                      "coverage_remaining") if k in event}))
        if key == "turn: obligation resuming":
            resumed[event["turn"]] = event["source"]
        if key == "speak: turn truncated":
            interrupted.append(event["turn"])
        if key == "turn: obligation spoken":
            finished.append(event["turn"])
    summary = dict(call=call["id"], build=call["build"], scenario=plan["scenario"],
                   script=plan["config_sha256"], receiver_turns=report["remote_turn_count"],
                   termination=report["termination_reason"], actions=completed,
                   all_triggered=actions_played(actions, outcomes), failures=report["failures"],
                   completed=stats(ms), interrupted=stats(cuts), missing=len(ts)-len(measured),
                   including_interrupted=stats(ms+cuts), resumed=resumed, spoken=finished,
                   interrupted_resumptions=[i for i in interrupted if i in resumed],
                   quote=quote_summary(call, timeline))
    # Caller end and playback start share the journal clock. Do not infer
    # callback latency from the conversational first-content distribution.
    callers = [{k: item[k] for k in ("start_s", "t_s", "text", "total_ms") if k in item}
               for item in call["transcript"] if item["who"] == "caller"]
    return dict(summary=summary, callers=callers, timeline=timeline), ms, cuts


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("captures", nargs="+", type=Path)
    args = parser.parse_args()
    results, values, truncated = [], [], []
    for folder in args.captures:
        result, durations, cuts = score(folder)
        if any(r["summary"]["call"] == result["summary"]["call"] for r in results):
            raise ValueError("duplicate recording")
        results.append(result)
        values.extend(durations)
        truncated.extend(cuts)
    print(json.dumps(dict(completed=stats(values), including_interrupted=stats(values+truncated),
                          calls=results), ensure_ascii=False, indent=2))
