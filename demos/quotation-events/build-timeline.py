"""Refresh the offline replay data from the archived simulator traces and MP3s."""
import array
import json
import subprocess
from datetime import datetime
from pathlib import Path

ROOT = Path(__file__).resolve().parent
CASES = [
    ("name-pending/run-2", "Question while waiting", "Xiaocui answers her name while both pricing jobs are pending."),
    ("comparison-reverse/run-3", "300万 returns first", "The 300万 result arrives first. The comparison waits for 200万."),
    ("replacement-series/run-1", "Replace 200万", "The caller switches to 300万. The old callback arrives and is ignored."),
]


def replay(case, title, summary):
    stem = "evidence/" + case
    trace = json.loads((ROOT / (stem + "-trace.json")).read_text())
    start = datetime.fromisoformat(trace["recording_start"])
    events = []

    def add(at, kind, detail, **fields):
        t = (datetime.fromisoformat(at) - start).total_seconds()
        events.append(dict(t=round(t, 6), kind=kind, detail=detail, **fields))

    jobs = {}
    for row in trace["history"]["history"]:
        kind, detail = row["action"], row["detail"]
        fields = {}
        if kind == "pricing started":
            job, coverage, delay = detail.split(" · ")
            jobs[job] = coverage.removeprefix("三者险")
            fields = dict(tier=jobs[job], delay=delay)
        elif "callback" in kind:
            fields["tier"] = jobs[detail.split(" · ")[1]]
        elif kind in ("caller intent", "eligible readout"):
            fields["template"] = detail.split(" · ")[1 if kind == "caller intent" else 0]
        add(row["at"], kind, detail, **fields)
    for row in trace["caller_asr"]:
        add(row["at"], "Caller ASR", row["text"])
    for row in trace["tool_calls"]:
        add(row["at"], "quote_total", json.dumps(row["arguments"], ensure_ascii=False))
    for row in trace["output_segments"]:
        add(row["at"], "Xiaocui playback", row["text"])
    pcm = array.array("h")
    pcm.frombytes(subprocess.check_output(["ffmpeg", "-v", "error", "-i", str(ROOT / (stem + ".mp3")), "-ar", "8000", "-ac", "1", "-f", "s16le", "-"]))
    peaks = [max(map(abs, pcm[i:i + 320]), default=0) for i in range(0, len(pcm), 320)]
    return dict(title=title, summary=summary, audio=stem + ".mp3", trace=stem + "-trace.json",
                call=trace["call"], duration=len(pcm)/8000, peaks=peaks, events=sorted(events, key=lambda e:e["t"]))


if __name__ == "__main__":
    data = [replay(*case) for case in CASES]
    (ROOT / "timeline-data.js").write_text("const replays = " + json.dumps(data, ensure_ascii=False, separators=(",", ":")) + ";\n")
