"use strict";
const $ = id => document.getElementById(id);
const audio = $("audio");
let run, selected = null, lastIndex = -2, frame;
const seconds = n => (n < 0 ? "−" : "") + Math.abs(n).toFixed(3) + " s";
const isCallback = e => e.kind.includes("callback");
const isSpeech = e => ["Caller ASR", "Xiaocui playback"].includes(e.kind);
function node(tag, text, cls) {
  const el = document.createElement(tag);
  if (text !== undefined) el.textContent = text;
  if (cls) el.className = cls;
  return el;
}
function inspect(index) {
  if (index < 0 || index >= run.events.length) return;
  audio.pause();
  selected = index;
  audio.currentTime = Math.max(0, Math.min(run.duration, run.events[index].t));
  update();
  const row = $("log").children[index];
  $("log").scrollTop = Math.max(0, row.offsetTop - $("log").firstElementChild.offsetTop - 90);
}
function detail(e) {
  if (e.kind === "pricing started") return e.tier + " · sampled delay " + e.delay;
  if (isCallback(e)) return e.tier + " · quotation.ready" + (e.kind.startsWith("superseded") ? " · discarded" : "");
  return e.detail;
}
function plot() {
  const board = $("board");
  board.replaceChildren();
  function lane(name, color) {
    const line = node("div", undefined, "lane"), track = node("div", undefined, "track");
    track.style.setProperty("--color", color);
    track.onclick = event => {
      const rect = track.getBoundingClientRect();
      selected = null;
      audio.currentTime = Math.max(0, Math.min(run.duration, (event.clientX - rect.left) / rect.width * run.duration));
      update();
    };
    line.append(node("b", name), track);
    board.append(line);
    return track;
  }
  const wave = lane("Call audio", "#9cc4b2");
  const max = Math.max(1, ...run.peaks);
  const path = run.peaks.map((p, i) => {
    const h = p / max * 14;
    return "M" + i + " " + (15-h).toFixed(2) + "v" + (2*h).toFixed(2);
  }).join(" ");
  wave.innerHTML = '<svg viewBox="0 0 '+ run.peaks.length +' 30" preserveAspectRatio="none" aria-hidden="true"><path d="'+path+'" fill="none" stroke="#a7ccba"/></svg>';
  function mark(track, start, end) {
    const el = node("i", undefined, end === undefined ? "mark" : "bar");
    el.style.left = (100 * start / run.duration) + "%";
    if (end !== undefined) el.style.width = (100 * (end-start) / run.duration) + "%";
    track.append(el);
  }
  function eventsLane(label, color, filter) {
    const track = lane(label, color);
    run.events.filter(filter).forEach(e => mark(track, e.t));
  }
  eventsLane("Caller ASR", "#87d3bb", e => e.kind === "Caller ASR");
  for (const tier of ["200万", "300万"]) {
    const track = lane(tier + " pricing", tier === "200万" ? "#81acff" : "#bb9de3");
    const start = run.events.find(e => e.kind === "pricing started" && e.tier === tier);
    const end = run.events.find(e => isCallback(e) && e.tier === tier);
    if (start && end) mark(track, start.t, end.t);
  }
  eventsLane("Callbacks", "#ffbf65", isCallback);
  eventsLane("Readout", "#e698b1", e => ["caller intent","eligible readout","playback completed"].includes(e.kind));
  eventsLane("Xiaocui audio", "#9ccf8b", e => e.kind === "Xiaocui playback");
  const axis = node("div", undefined, "axis"), ticks = node("div", undefined, "ticks");
  for (let i = 0; i <= 4; i++) ticks.append(node("span", (i*run.duration/4).toFixed(1)+"s"));
  axis.append(node("b"), ticks); board.append(axis);
}
function update() {
  const t = audio.currentTime || 0;
  const index = selected ?? run.events.findLastIndex(e => e.t <= t);
  $("clock").textContent = seconds(t);
  $("board").style.setProperty("--pos", Math.min(100, t*100/run.duration) + "%");
  if (lastIndex === index) return;
  lastIndex = index;
  const state = {"200万":"Idle", "300万":"Idle"};
  let readout = "Waiting for request", caption = "—";
  for (const e of run.events.slice(0, index+1)) {
    if (e.kind === "pricing started") state[e.tier] = "Pricing";
    if (e.kind === "caller intent") {
      readout = e.template + " · waiting";
      if (e.detail.startsWith("revision 2") && e.template === "template") state["200万"] = "Superseded";
    }
    if (isCallback(e)) state[e.tier] = e.kind.startsWith("superseded") ? "Callback ignored" : "Ready";
    if (e.kind === "eligible readout") readout = e.template + " · eligible";
    if (e.kind === "Xiaocui playback" && /\d+元/.test(e.detail)) readout = "Reading price";
    if (e.kind === "playback completed") readout = "Readout complete";
    if (isSpeech(e)) caption = e.kind + " · " + e.detail;
  }
  $("q200").textContent = state["200万"]; $("q300").textContent = state["300万"];
  $("readout").textContent = readout; $("caption").textContent = caption;
  Array.from($("log").children).forEach((r, i) => r.classList.toggle("active", i === index));
  $("prev").disabled = index <= 0; $("next").disabled = index >= run.events.length-1;
  if (!audio.paused && index >= 0) {
    const row = $("log").children[index];
    $("log").scrollTop = row.offsetTop - $("log").firstElementChild.offsetTop - 90;
  }
}
function choose(i) {
  audio.pause(); run = replays[i]; selected = null; lastIndex = -2;
  audio.src = run.audio; audio.load(); audio.playbackRate = Number($("speed").value);
  $("title").textContent = run.title; $("summary").textContent = run.summary; $("source").href = run.trace;
  Array.from($("tabs").children).forEach((b, j) => b.setAttribute("aria-pressed", String(i === j)));
  $("log").replaceChildren(...run.events.map((e, j) => {
    const b = node("button", undefined, "row");
    b.append(node("time", seconds(e.t)), node("strong", e.kind), node("span", detail(e)));
    b.onclick = () => inspect(j); return b;
  }));
  $("log").scrollTop = 0; plot(); update();
}
for (const [i,r] of replays.entries()) {
  const b = node("button", r.title); b.onclick = () => choose(i); $("tabs").append(b);
}
$("first").onclick = () => inspect(run.events.findIndex(isCallback));
$("prev").onclick = () => inspect(lastIndex-1); $("next").onclick = () => inspect(lastIndex+1);
$("speed").onchange = () => { audio.playbackRate = Number($("speed").value); };
audio.addEventListener("play", () => {
  selected = null;
  function tick() { update(); if (!audio.paused) frame = requestAnimationFrame(tick); }
  cancelAnimationFrame(frame); tick();
});
audio.addEventListener("seeking", () => {
  if (selected !== null && Math.abs(audio.currentTime - Math.max(0,Math.min(run.duration,run.events[selected].t))) > .015) selected = null;
  update();
});
for (const event of ["timeupdate","loadedmetadata","pause","ended"]) audio.addEventListener(event,update);
choose(0);
