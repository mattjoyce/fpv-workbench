// Flight explorer client. One clock for everything: T, seconds since the epoch on the radio clock.
"use strict";
const $ = (id) => document.getElementById(id);
const TZ = "Australia/Sydney";
const KIND_COLOR = {
  crash: "--crash", "rearm-attempt": "--info", turtle: "--turtle", manoeuvre: "--pull", landing: "--landing",
  arm: "--arm", disarm: "--arm", takeoff: "--knock", "turtle-flip": "--turtle",
};
// Text from Anam and from file names is data, never markup: escape it before it goes into innerHTML.
const esc = (v) => String(v ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[c]);
const css = (v) => getComputedStyle(document.documentElement).getPropertyValue(v).trim();
const evColor = (e) => css(e.kind === "crash" && e.severity !== "major" ? "--knock" : (KIND_COLOR[e.kind] || "--info"));
const evLabel = (e) => (e.kind === "crash" && e.severity !== "major" ? "knock" : e.kind === "rearm-attempt" ? "blocked" : e.kind === "manoeuvre" ? "pull" : e.kind);

// Arm and disarm are Anam kinds, but most sessions hold none yet. The page derives them from the blackbox logs: one log is one arm, at
// `start` (the same instant as the log's `at`) and ending `duration_s` later. Each carries `derived: true`
// and a synthetic id (`arm:<log id>`, `disarm:<log id>`) so nothing mistakes it for an Anam event id.
// A log with no usable duration gets an arm and no disarm. Where Anam holds an arm or a disarm for a log, that one
// stands and the page's own is dropped.
const ARM_KINDS = ["arm", "disarm"];
function armEvents(sess) {
  const out = [];
  // Some sessions already hold an Anam arm or disarm fact for a log (with Matt's note); that one stands and the page derives only what Anam lacks.
  const anamOf = (kind) => new Set((sess.events || []).filter((e) => e.kind === kind).map((e) => e.log_id));
  const anamArm = anamOf("arm");
  const anamDisarm = anamOf("disarm");
  for (const b of sess.blackbox || []) {
    const t = Number.isFinite(b.start) ? b.start : Date.parse(b.at) / 1000;
    if (!Number.isFinite(t)) continue;
    const flight = (sess.flights || []).find((f) => (f.arms || []).some((a) => a.log_id === b.id));
    const file = b.file?.path?.split("/").pop() ?? b.id;
    const base = { log_id: b.id, flight_id: flight?.id, derived: true, evidence: ["blackbox"] };
    if (!anamArm.has(b.id)) out.push({ ...base, id: `arm:${b.id}`, kind: "arm", t, title: "armed", detail: `Armed: the start of blackbox log ${file} (${b.id}). Derived from the log, not an Anam event.` });
    if (!anamDisarm.has(b.id) && Number.isFinite(b.duration_s) && b.duration_s > 0) {
      out.push({ ...base, id: `disarm:${b.id}`, kind: "disarm", t: t + b.duration_s, title: "disarmed", detail: `Disarmed: the end of blackbox log ${file} (${b.id}), ${b.duration_s} s after arming. Derived from the log, not an Anam event.` });
    }
  }
  return out;
}

let B = null;            // session bundle from /api/session
let T = 0;               // current time
let rec = null;          // recording on screen
let pack = null;         // flight (pack) whose charts are shown
let charts = [];         // uPlot instances for the pack
let tele = { bb: [], tx: [] }; // loaded telemetry for the pack
let hidden = new Set();
let SPAN = null;         // {a, b}: a selected stretch of time, shareable
let LOOP = false;
const video = $("video");

// Focus axis: x = asinh((t - T) / K). Linear within about K seconds of the playhead, logarithmic beyond.
const AX = { mode: "linear", K: 3, W: 90 };
const fwd = (t) => Math.asinh((t - T) / AX.K);
const inv = (x) => T + AX.K * Math.sinh(x);

const fmt = (t, d = 1) => {
  if (!isFinite(t)) return "--:--:--";
  // Round to the digits shown first, so .96 reads as the next second's .0 and not the last second's.
  const r = Math.round(t * 10 ** d) / 10 ** d;
  const whole = Math.floor(r);
  const s = new Date(whole * 1000).toLocaleTimeString("en-GB", { timeZone: TZ, hour12: false });
  const frac = (r - whole).toFixed(d).slice(1);
  return s + (d ? frac : "");
};
const offsetOf = (iso) => (iso.match(/([+-]\d\d:\d\d|Z)$/) || ["+11:00"])[0];
function parseT(s) {
  if (/^\d+(\.\d+)?$/.test(s) && +s > 1e9) return +s;
  const ses = B.session; const date = ses.at.slice(0, 10);
  const t = Date.parse(`${date}T${s.length === 5 ? s + ":00" : s}${offsetOf(ses.at)}`) / 1000;
  return isFinite(t) ? t : null;
}
function lowerBound(a, v) { let lo = 0, hi = a.length; while (lo < hi) { const m = (lo + hi) >> 1; if (a[m] < v) lo = m + 1; else hi = m; } return lo; }

// ------------------------------------------------------------------ references
const FT = window.workbenchFlightTime;
const flightTime = (f, t) => FT.at(f, B.logs, t);
const packName = (f) => (f.pack ? `Pack ${f.pack}` : "Unnumbered pack");
// The pack of a refAt in the copied text.
const packText = (r) => (r.flight ? packName(r.flight).toLowerCase() : "between packs");
function refAt(t) {
  const r = B.clips.find((r) => t >= r.start && t <= r.start + (r.duration_s || 0));
  const b = B.blackbox.find((b) => t >= b.start - 0.05 && t <= b.start + b.duration_s + 0.05);
  const f = B.flights.find((f) => t >= f.start - 20 && t <= f.end + 20);
  return { t, clock: fmt(t), ft: flightTime(f, t), clip: r ? r.path.split("/").pop() : null, clipT: r ? t - r.start : null,
           flight: f, log: b ? b.file.path.split("/").pop() : null, logId: b ? b.id : null, logT: b ? t - b.start : null };
}
// A moment in one line: pack and flight time first, then the clip, then the radio time.
const short = (t) => {
  const r = refAt(t);
  return [r.flight && packName(r.flight), FT.brief(r.ft), r.clip && `${r.clip.replace(".mov", "")} at ${FT.mmss(r.clipT)}`, r.clock].filter(Boolean).join(" \u00b7 ");
};
const linkFor = (a, b) => `${location.origin}/#s=${B.session.id}&t=${fmt(a)}${b != null ? `&to=${fmt(b)}` : ""}${AX.mode === "focus" ? "&axis=focus" : ""}`;
function refText(a, b) {
  const ra = refAt(a), rb = b != null ? refAt(b) : null;
  const ses = `${B.session.at.slice(0, 10)} ${B.session.title}`;
  const L = [];
  if (!rb) {
    L.push(`${ses}, ${packText(ra)}`);
    if (ra.ft) L.push(`Flight time: ${FT.text(ra.ft)}`);
    L.push(`${ra.clock} radio clock`);
    if (ra.clip) L.push(`Video: ${ra.clip} at ${ra.clipT.toFixed(2)} s`);
    if (ra.log) L.push(`Blackbox: ${ra.log} (${ra.logId}) at ${ra.logT.toFixed(2)} s`);
  } else {
    L.push(`${ses}, ${ra.flight === rb.flight ? packText(ra) : `${packText(ra)} to ${packText(rb)}`}`);
    if (ra.ft || rb.ft) L.push(`Flight time: ${FT.text(ra.ft)} to ${FT.text(rb.ft)}`);
    L.push(`${ra.clock} to ${rb.clock} radio clock (${(b - a).toFixed(1)} s)`);
    if (ra.clip && ra.clip === rb.clip) L.push(`Video: ${ra.clip} ${ra.clipT.toFixed(2)} to ${rb.clipT.toFixed(2)} s`);
    else if (ra.clip || rb.clip) L.push(`Video: ${ra.clip ?? "none"} at ${ra.clipT?.toFixed(2) ?? "-"} s to ${rb.clip ?? "none"} at ${rb.clipT?.toFixed(2) ?? "-"} s`);
    if (ra.log && ra.log === rb.log) L.push(`Blackbox: ${ra.log} (${ra.logId}) ${ra.logT.toFixed(2)} to ${rb.logT.toFixed(2)} s`);
    const ev = B.events.filter((e) => e.t >= a && e.t <= b && !e.derived && !ARM_KINDS.includes(e.kind)); // arms and disarms, derived or from Anam: the blackbox line above says it already
    if (ev.length) L.push(`Events: ${ev.map((e) => `${fmt(e.t)} ${e.label}`).join(", ")}`);
  }
  L.push(linkFor(a, b ?? null));
  return L.join("\n");
}
function copyText(text, what) {
  // the async clipboard needs https or localhost; on the tailnet address fall back to a selection copy
  const done = (ok) => { showRefs(text); toast(ok ? `${what} copied` : `${what}: select the text below and copy`); };
  if (navigator.clipboard && window.isSecureContext) return navigator.clipboard.writeText(text).then(() => done(true), () => done(fallback(text)));
  done(fallback(text));
}
function fallback(text) {
  const ta = document.createElement("textarea"); ta.value = text; ta.style.position = "fixed"; ta.style.opacity = "0";
  document.body.append(ta); ta.select(); let ok = false; try { ok = document.execCommand("copy"); } catch {} ta.remove(); return ok;
}
function showRefs(text) { const el = $("refs"); el.hidden = false; el.querySelector("pre").textContent = text; }

// ------------------------------------------------------------------ load
async function getJSON(u) { const r = await fetch(u); if (!r.ok) throw new Error(`${u}: ${r.status}`); return r.json(); }

// Anam's W and how old it is, from /api/status every 10 s (card 5.1).
let ST = null;
const ago = (s) => (s < 120 ? `${Math.round(s)} s` : `${Math.round(s / 60)} min`);
const clock = (iso) => new Date(iso).toLocaleTimeString("en-AU", { timeZone: TZ, hour: "2-digit", minute: "2-digit" });
function showW() {
  if (!B) return;
  let text = `Anam W ${B.w}`;
  if (ST?.down) text = `workbench not answering, showing W ${B.w}`;
  else if (ST && !ST.anam.answering) text = `Anam not answering since ${clock(ST.anam.since)}, showing W ${B.w}`;
  else if (ST && ST.w != null) text += `, checked ${ago(ST.age_s)} ago${ST.w !== B.w ? `, W ${ST.w} is newer: reload` : ""}`;
  $("w").textContent = text;
}
async function pollStatus() {
  try { ST = await getJSON("/api/status"); } catch { ST = { down: true }; }
  showW();
}

async function init() {
  pollStatus(); setInterval(pollStatus, 10000);
  const { sessions } = await getJSON("/api/sessions");
  const sel = $("session");
  for (const s of sessions) {
    const o = document.createElement("option");
    o.value = s.id; o.textContent = `${s.at.slice(0, 10)}  ${s.title}`; sel.append(o);
  }
  const h = new URLSearchParams(location.hash.slice(1));
  const sid = h.get("s") || sessions.find((s) => s.packs)?.id || sessions[0].id;
  sel.value = sid;
  sel.onchange = () => { location.hash = `s=${sel.value}`; openSession(sel.value); };
  buildReadout();
  if (h.get("axis") === "focus") { AX.mode = "focus"; $("axis").value = "focus"; }
  await openSession(sid, h.get("t"));
  if (h.get("to")) { const b = parseT(h.get("to")); if (b && b > T) setSpan(T, b); }
}

async function openSession(sid, tParam) {
  B = await getJSON(`/api/session?id=${encodeURIComponent(sid)}`);
  B.recordings.sort((a, b) => a.start - b.start);
  // A sound recording is a media.recording too, and it is no video: only clips go on screen.
  B.clips = B.recordings.filter((r) => r.kind !== "sound");
  B.logs = new Map(B.blackbox.map((b) => [b.id, b]));
  // A flight with no ended_at comes with its end at its start. It lasts at least as long as its logs.
  for (const f of B.flights) f.end = Math.max(f.end, ...(f.arms || []).map((a) => B.logs.get(a.log_id)).filter((b) => b?.duration_s > 0).map((b) => b.start + b.duration_s));
  B.events.push(...armEvents(B));
  B.events.sort((a, b) => a.t - b.t); // stable: an Anam event and a derived one at the same instant keep their order
  B.events.forEach((e) => (e.label = evLabel(e)));
  showW();
  vidLoadSeq++; pack = null; rec = null; activeVersion = "original"; syncVersionControl(null); video.removeAttribute("src"); video.load();
  // Nothing of the last session stays: its telemetry, its charts and its span.
  tele = { bb: [], tx: [] }; buildCharts(); setSpan(null);
  $("loading").hidden = true;
  zoom.setRecordings(B.recordings);
  drawFilters(); drawEvents(); drawStrip(); drawMap(); drawNotes();
  window.workbenchLanes.load(B, scrubber);
  // With no moment in the link, open on the first pack that has video: an early pack may have none.
  const first = B.flights.find((f) => B.clips.some((r) => r.start < f.end && r.start + (r.duration_s || 0) > f.start));
  const opening = first?.start ?? B.clips[0]?.start ?? B.flights[0]?.start ?? Date.parse(B.session.at) / 1000;
  const t = tParam ? parseT(tParam) : opening;
  // A clip can start after its pack does, and the page opens on a picture.
  const clip = !tParam && first && B.clips.find((r) => r.start < first.end && r.start + (r.duration_s || 0) > first.start);
  await seek(clip ? Math.max(t, clip.start) : (t ?? opening), false);
}

// ------------------------------------------------------------------ time and video
const recAt = (t) => B.clips.find((r) => t >= r.start && t <= r.start + (r.duration_s || 0));
const flightAt = (t) => B.flights.find((f) => t >= f.start - 20 && t <= f.end + 20)
  || B.flights.reduce((best, f) => (!best || Math.abs(f.start - t) < Math.abs(best.start - t) ? f : best), null);

let preferredVersion = "original";
let activeVersion = "original";
let vidLoadSeq = 0;

function clipVersionURL(r, ver) {
  if (!r) return "";
  if (ver && ver !== "original" && Array.isArray(r.versions)) {
    const match = r.versions.find((v) => v.id === ver);
    if (match) return match.url;
  }
  return r.url;
}

function effectiveVersion(r) {
  if (r && Array.isArray(r.versions) && r.versions.some((v) => v.id === preferredVersion)) {
    return preferredVersion;
  }
  return "original";
}

function syncVersionControl(r) {
  const wrap = $("vidver-wrap");
  const sel = $("vidver");
  const vers = r && Array.isArray(r.versions) ? r.versions : [];
  if (vers.length === 0) {
    wrap.hidden = true;
    sel.innerHTML = '<option value="original">Original</option>';
    sel.value = "original";
    return "original";
  }
  wrap.hidden = false;
  sel.innerHTML = ['<option value="original">Original</option>']
    .concat(vers.map((v) => `<option value="${esc(v.id)}">${esc(v.label)}</option>`))
    .join("");
  const chosen = effectiveVersion(r);
  sel.value = chosen;
  return chosen;
}

function loadClipSource(r, ver, play) {
  const seq = ++vidLoadSeq;
  activeVersion = ver;
  video.pause();
  $("loading").hidden = false;
  video.src = clipVersionURL(r, ver);
  video.addEventListener("loadedmetadata", () => {
    if (seq !== vidLoadSeq) return;
    $("loading").hidden = true;
    if (rec === r) {
      video.currentTime = Math.max(0, T - r.start);
      if (play) video.play().catch(() => {});
    }
  }, { once: true });
}

async function seek(t, play) {
  T = t;
  const r = recAt(t);
  if (r) {
    $("novideo").hidden = true;
    if (rec !== r) {
      rec = r;
      const ver = syncVersionControl(r);
      loadClipSource(r, ver, play);
    } else {
      video.currentTime = Math.max(0, t - r.start);
      if (play) video.play().catch(() => {});
    }
  } else {
    vidLoadSeq++;
    rec = null; activeVersion = "original";
    syncVersionControl(null);
    video.pause(); video.removeAttribute("src"); video.load();
    $("loading").hidden = true;
    $("novideo").hidden = false;
  }
  await update(t);
}

let lastPaint = 0;
async function update(t) {
  T = t;
  $("clock").textContent = fmt(t);
  const f = flightAt(t);
  $("where").textContent = f ? [packName(f), FT.brief(flightTime(f, t))].filter(Boolean).join(" \u00b7 ") : "";
  if (f && f !== pack) { await loadPack(f); t = T; } // a seek made while the pack loaded has moved T: paint that moment, not this old one
  $("clipinfo").textContent = rec ? `${rec.path.split("/").pop()} at ${(t - rec.start).toFixed(2)} s` : "no video";
  $("vtime").textContent = rec ? `${rec.path.split("/").pop().replace(".mov", "")} ${(t - rec.start).toFixed(1)} s` : "";
  $("play").textContent = video.paused ? "Play" : "Pause";
  if (AX.mode === "focus") refocus(); else placePlayheads();
  readout(); tiles.frame(); drawSticks(); markCurrentEvent(); stripHead(); drawClipRow();
  soundFrame();
  if (!video.paused) {
    const now = performance.now();
    if (now - lastPaint > 2000) { lastPaint = now; history.replaceState(null, "", `#s=${B.session.id}&t=${fmt(t)}`); }
  }
}

function tick() {
  if (rec && !video.paused && !video.seeking && !drag) {
    const t = rec.start + video.currentTime;
    if (SPAN && LOOP && t > SPAN.b) seek(SPAN.a, true); else update(t);
  }
  requestAnimationFrame(tick);
}
video.addEventListener("ended", () => {
  const i = B.clips.indexOf(rec);
  const next = B.clips[i + 1];
  if (next && next.start - (rec.start + (rec.duration_s || 0)) < 120) seek(next.start, true);
});
video.addEventListener("error", () => {
  $("loading").hidden = true;
  if (video.getAttribute("src")) toast("The video did not load");
});
video.addEventListener("pause", () => update(rec ? rec.start + video.currentTime : T));
video.addEventListener("play", () => update(T));

// ------------------------------------------------------------------ pack telemetry and charts
async function loadPack(f) {
  pack = f;
  const ids = f.arms.map((a) => a.log_id).filter((id) => B.blackbox.find((b) => b.id === id && b.has_csv));
  const txs = B.radio.filter((x) => x.start >= f.start - 30 && x.start <= f.end + 5);
  const bb = [];
  for (const id of ids) bb.push(await getJSON(`/api/bb?id=${encodeURIComponent(id)}`).catch(() => null)); // one at a time
  const tx = [];
  for (const x of txs) tx.push(await getJSON(`/api/tx?id=${encodeURIComponent(x.id)}`).catch(() => null));
  // A newer pack may have been chosen while these were loading. Then they are not wanted, and tele stays as it is.
  if (pack !== f) return;
  const arms = bb.filter(Boolean), links = tx.filter(Boolean);
  // Motor sound (rung 7.3): the four motor commands and eRPM readings go in flat too. A log with no eRPM has no e0..e3, so its
  // arm gets rows of nulls to keep the arms joined in step.
  const MOTOR_KEYS = ["m0", "m1", "m2", "m3", "e0", "e1", "e2", "e3"];
  // A log whose header states no throttle curve has no thr_stick, and its stick is drawn from thr as it is.
  const withE = arms.map((d) => ({ ...d, thr_stick: d.thr_stick ?? d.thr, ...Object.fromEntries(MOTOR_KEYS.map((k) => [k, d[k] ?? d.t.map(() => null)])) }));
  const b = concat(withE, ["thr", "thr_stick", "mot", "roll", "pitch", "yaw", "v", "a", "g", "z", ...MOTOR_KEYS]);
  b.poles = arms.find((d) => Number.isInteger(d.poles))?.poles ?? null; // the quad's motor poles, from the first log that has them
  const x = concat(links, ["rq", "rssi"]);
  b.thrPct = b.thr.map((v) => (v == null ? null : (v - 1000) / 10));
  b.motPct = b.mot.map((v) => (v == null ? null : v / 20.47));
  tele = { bb: arms, tx: links, flat: { bb: b, tx: x } };
  buildCharts();
}

function concat(list, keys) {
  // join arms, with a null row between so the lines break across gaps
  const out = Object.fromEntries(["t", ...keys].map((k) => [k, []]));
  const arms = list.filter((d) => d.t.length); // an arm with no usable rows has no last time to break the line after
  arms.forEach((d, i) => {
    if (i) { out.t.push(arms[i - 1].t.at(-1) + 0.05); keys.forEach((k) => out[k].push(null)); }
    out.t.push(...d.t); keys.forEach((k) => out[k].push(...d[k]));
  });
  return out;
}

const X = (t) => (AX.mode === "focus" ? fwd(t) : t);
const XI = (x) => (AX.mode === "focus" ? inv(x) : x);

function eventsPlugin() {
  return {
    hooks: {
      draw: (u) => {
        const ctx = u.ctx; const [x0, x1] = [u.scales.x.min, u.scales.x.max];
        ctx.save(); ctx.lineWidth = 1 * devicePixelRatio;
        if (SPAN) {
          const a = Math.max(u.bbox.left, u.valToPos(X(SPAN.a), "x", true)), b = Math.min(u.bbox.left + u.bbox.width, u.valToPos(X(SPAN.b), "x", true));
          if (b > a) { ctx.fillStyle = "rgba(255,224,102,0.10)"; ctx.fillRect(a, u.bbox.top, b - a, u.bbox.height); }
        }
        for (const e of B.events) {
          if (hidden.has(e.label)) continue;
          const xv = X(e.t);
          if (xv < x0 || xv > x1) continue;
          const x = Math.round(u.valToPos(xv, "x", true));
          ctx.strokeStyle = evColor(e); ctx.globalAlpha = e.derived || e.label === "knock" ? 0.5 : 0.9;
          ctx.beginPath(); ctx.moveTo(x, u.bbox.top); ctx.lineTo(x, u.bbox.top + u.bbox.height); ctx.stroke();
        }
        ctx.restore();
      },
    },
  };
}

// chart definitions: title, height, series, data columns, y axes
function chartDefs() {
  const ax = (label) => [{ scale: "y", label, stroke: css("--muted"), grid: { stroke: "#2c343c" }, size: 50 }];
  const two = (a, la, b, lb) => [{ scale: a, label: la, stroke: css("--muted"), grid: { stroke: "#2c343c" }, size: 50 }, { scale: b, side: 1, label: lb, stroke: css("--muted"), grid: { show: false }, size: 50 }];
  const defs = [
    { title: "Throttle and motors, %", h: 130, src: "bb", cols: ["thrPct", "motPct"], axes: ax("%"),
      series: [{ label: "throttle %", stroke: css("--play"), width: 1.5, scale: "y" }, { label: "motors %", stroke: "#888", width: 1, scale: "y" }] },
    { title: "Sticks (roll, pitch, yaw)", h: 130, src: "bb", cols: ["roll", "pitch", "yaw"], axes: ax("cmd"),
      series: [{ label: "roll", stroke: "#ff6b6b", scale: "y" }, { label: "pitch", stroke: "#51cf66", scale: "y" }, { label: "yaw", stroke: "#4dabf7", scale: "y" }] },
    { title: "Acceleration: peak total g, and Z (+1 upright, -1 on its back)", h: 130, src: "bb", cols: ["g", "z"], axes: ax("g"),
      series: [{ label: "peak g", stroke: css("--crash"), width: 1.2, scale: "y" }, { label: "Z g", stroke: css("--accent"), width: 1, scale: "y" }] },
    { title: "Battery", h: 120, src: "bb", cols: ["v", "a"], axes: two("v", "V", "a", "A"),
      series: [{ label: "volts", stroke: css("--landing"), scale: "v" }, { label: "amps", stroke: css("--knock"), scale: "a" }] },
  ];
  if (tele.flat.tx.t.length) defs.push({ title: "Link (radio log)", h: 110, src: "tx", cols: ["rq", "rssi"], axes: two("q", "%", "r", "dBm"),
    series: [{ label: "RQly %", stroke: css("--turtle"), scale: "q" }, { label: "1RSS dBm", stroke: "#adb5bd", scale: "r" }] });
  return defs;
}

const FOCUS_TICKS = [-60, -30, -10, -5, -2, 0, 2, 5, 10, 30, 60];
function focusData(d) {
  // slice to the window around T and map x through the focus transform
  const s = d.src === "bb" ? tele.flat.bb : tele.flat.tx;
  const i0 = lowerBound(s.t, T - AX.W), i1 = lowerBound(s.t, T + AX.W);
  const xs = new Array(i1 - i0);
  for (let i = i0; i < i1; i++) xs[i - i0] = fwd(s.t[i]);
  return [xs, ...d.cols.map((c) => s[c].slice(i0, i1))];
}
function linearData(d) { const s = d.src === "bb" ? tele.flat.bb : tele.flat.tx; return [s.t, ...d.cols.map((c) => s[c])]; }

function buildCharts() {
  const host = $("charts"); host.innerHTML = ""; charts.forEach((c) => c.destroy()); charts = [];
  if (!tele.flat) return;
  const width = host.clientWidth || 900;
  const focus = AX.mode === "focus";
  const xr = focus ? [fwd(T - AX.W), fwd(T + AX.W)] : [pack.start - 5, pack.end + 5];
  for (const d of chartDefs()) {
    const div = document.createElement("div"); div.className = "chart";
    div.innerHTML = `<div class="title">${d.title}</div>`; host.append(div);
    const xAxis = focus
      ? { stroke: css("--muted"), grid: { stroke: "#2c343c" }, splits: () => FOCUS_TICKS.map((s) => Math.asinh(s / AX.K)),
          values: (u, sp) => sp.map((x) => { const s = Math.round(AX.K * Math.sinh(x)); return s === 0 ? "now" : (s > 0 ? "+" : "") + s + " s"; }) }
      : { stroke: css("--muted"), grid: { stroke: "#2c343c" } };
    const u = new uPlot({
      width, height: d.h, series: [{ value: (u, v) => (v == null ? "--" : short(XI(v))) }, ...d.series], axes: [xAxis, ...d.axes],
      scales: { x: focus ? { time: false, range: () => [Math.asinh(-AX.W / AX.K), Math.asinh(AX.W / AX.K)] } : { time: true, min: xr[0], max: xr[1] } },
      tzDate: (ts) => uPlot.tzDate(new Date(ts * 1e3), TZ),
      cursor: { sync: { key: "fpv", setSeries: false }, drag: { x: !focus, y: false } },
      legend: { live: true }, plugins: [eventsPlugin()],
      hooks: { setScale: [(u, k) => { if (k !== "x" || focus) return; charts.forEach((c) => c !== u && (c.scales.x.min !== u.scales.x.min || c.scales.x.max !== u.scales.x.max) && c.setScale("x", { min: u.scales.x.min, max: u.scales.x.max })); placePlayheads(); }] },
    }, focus ? focusData(d) : linearData(d), div);
    u._def = d;
    const head = document.createElement("div"); head.className = "playhead"; u.over.append(head); u._head = head;
    u.over.addEventListener("click", (ev) => { if (u.select.width > 2) return; seek(XI(u.posToVal(ev.offsetX, "x")), !video.paused); });
    u.over.addEventListener("dblclick", () => { if (!focus) charts.forEach((c) => c.setScale("x", { min: xr[0], max: xr[1] })); });
    charts.push(u);
  }
  placePlayheads();
}

let lastFocus = 0;
function refocus() {
  if (!tele.flat) return;
  // the transform moves with T, so the data are re-mapped; at most 20 times a second
  const now = performance.now();
  if (now - lastFocus < 50) { placePlayheads(); return; }
  lastFocus = now;
  for (const u of charts) u.setData(focusData(u._def), true);
  placePlayheads();
}

function placePlayheads() {
  for (const u of charts) {
    const x = u.valToPos(X(T), "x");
    u._head.style.display = x >= 0 && x <= u.over.clientWidth ? "" : "none";
    u._head.style.left = `${x}px`;
  }
}

function at(arr, ts, t) {
  if (!ts || !ts.length) return null;
  if (t < ts[0] - 0.5 || t > ts[ts.length - 1] + 0.5) return null;
  return arr[Math.min(lowerBound(ts, t), ts.length - 1)];
}

// ------------------------------------------------------------------ stick overlay
// Two gimbals over the video, Mode 2 (assumed: Matt flies a RadioMaster Pocket): the left one is
// throttle (up and down, low at the bottom) and yaw, the right one pitch (forward is up) and roll.
// Data: the blackbox stick commands from /api/bb, which are rcCommand[0..3]: roll, pitch and yaw run
// -500 to 500 and thr runs 1000 to 2000. Betaflight's rcCommand yaw is the reverse of the stick
// (legacy/scripts/radio_bbl_match.py), so a stick pushed right reads as negative yaw. rcCommand throttle
// has been through the craft's throttle curve, so the gimbal takes thr_stick, the server's undoing of
// it. thr stays the commanded throttle, for the chart and the readout.
// /api/tx carries no sticks, so with no blackbox at T the gimbals sit centred and dimmed.
const clamp1 = (v) => Math.max(-1, Math.min(1, v));
// Pure: stick commands to gimbal positions, each -1 to 1 with x to the right and y up. Null when any value is missing.
function stickPositions(s) {
  if (!s || ![s.roll, s.pitch, s.yaw, s.thr].every(Number.isFinite)) return null;
  return { lx: clamp1(-s.yaw / 500), ly: clamp1((s.thr - 1500) / 500), rx: clamp1(s.roll / 500), ry: clamp1(s.pitch / 500) };
}
// The sticks at T and for TRAIL_S before it, oldest first, each {lx, ly, rx, ry, age}; null with no sticks at T.
// The trail stops at a gap, so it never joins one arm to the next.
const TRAIL_S = 0.6;
function sticksNow() {
  const b = tele.flat?.bb;
  if (!b?.t?.length) return null;
  // Only the 40 ms bin holding T counts, so a gap between arms (or outside the
  // log) draws the dots dimmed rather than the next arm's first sticks, and
  // the sticks do not lead the picture by a bin.
  let i = lowerBound(b.t, T);
  if (i === b.t.length || b.t[i] > T) i -= 1;
  if (i < 0 || T - b.t[i] >= 0.04) return null;
  const out = [];
  for (let j = i; j >= 0 && T - b.t[j] <= TRAIL_S && (j === i || b.t[j + 1] - b.t[j] < 0.1); j--) {
    const p = stickPositions({ roll: b.roll[j], pitch: b.pitch[j], yaw: b.yaw[j], thr: b.thr_stick[j] });
    if (!p) break;
    out.unshift({ ...p, t: b.t[j], age: T - b.t[j] });
  }
  return out.length && out.at(-1).t === b.t[i] ? out : null;
}
// How fast one stick (x, y in -1 to 1) is moving at trail[i], 0 to 1, over up to two bins back so one step of
// the radio's own resolution does not flash. FAST is half-travels per second: full deflection in a quarter second.
const FAST = 4;
function intensity(trail, i, x, y) {
  const a = trail[Math.max(0, i - 2)], b = trail[i];
  if (!(b.t > a.t)) return 0;
  return Math.min(1, Math.hypot(b[x] - a[x], b[y] - a[y]) / (b.t - a.t) / FAST);
}
// Still is pale blue, moving is yellow, fast is red.
const heat = (v) => `hsl(${v < 0.5 ? 205 - v * 2 * 155 : 50 - (v - 0.5) * 2 * 50} ${70 + v * 30}% ${82 - v * 24}%)`;

let STICKS_ON = true;
const stickCv = $("sticks-cv");
const stickHit = $("sticks-hit"); // a transparent box over the pair: the canvas passes clicks through to the video, this takes the drag
let stickKey = null;
let stickPos = null; // where the pair's centre is, as fractions of the picture (fx, fy); null is the default place
let stickGeom = null; // the last layout, in canvas pixels: the picture, the pair's size and its centre
// The picture inside the video element: object-fit contain leaves bars when the clip is not 3:2.
function pictureRect(w, h) {
  const vw = video.videoWidth, vh = video.videoHeight;
  if (!vw || !vh) return { x: 0, y: 0, w, h };
  const k = Math.min(w / vw, h / vh);
  return { x: (w - vw * k) / 2, y: (h - vh * k) / 2, w: vw * k, h: vh * k };
}
// One stick's square, side s at (x, y): a faint frame, the trail fading with age, and the dot. xk and yk name the
// stick's axes in the trail's rows, -1 to 1, y up. With no trail the dot sits centred and grey.
function gimbal(ctx, x, y, s, trail, xk, yk) {
  const cx = x + s / 2, cy = y + s / 2, half = s * 0.42, dot = s * 0.07;
  ctx.save();
  ctx.fillStyle = "rgba(0,0,0,0.22)"; ctx.fillRect(x, y, s, s);
  ctx.strokeStyle = "rgba(255,255,255,0.35)"; ctx.lineWidth = 1; ctx.strokeRect(x + 0.5, y + 0.5, s - 1, s - 1);
  if (!trail) {
    ctx.fillStyle = "rgba(200,200,200,0.45)";
    ctx.beginPath(); ctx.arc(cx, cy, dot, 0, Math.PI * 2); ctx.fill();
    ctx.restore();
    return;
  }
  const px = (p) => cx + p[xk] * half, py = (p) => cy - p[yk] * half;
  ctx.lineCap = "round";
  for (let i = 1; i < trail.length; i++) {
    const fresh = Math.max(0, 1 - trail[i].age / TRAIL_S);
    ctx.globalAlpha = fresh * 0.85;
    ctx.strokeStyle = heat(intensity(trail, i, xk, yk)); ctx.lineWidth = dot * (0.4 + fresh);
    ctx.beginPath(); ctx.moveTo(px(trail[i - 1]), py(trail[i - 1])); ctx.lineTo(px(trail[i]), py(trail[i])); ctx.stroke();
  }
  const now = trail.at(-1);
  ctx.globalAlpha = 1;
  ctx.fillStyle = heat(intensity(trail, trail.length - 1, xk, yk));
  ctx.strokeStyle = "rgba(0,0,0,0.6)"; ctx.lineWidth = 1;
  ctx.beginPath(); ctx.arc(px(now), py(now), dot, 0, Math.PI * 2); ctx.fill(); ctx.stroke();
  ctx.restore();
}
// Each gimbal is a square whose side is 10% of the picture's height (at most 20% of its width, so a portrait
// clip keeps the pair on screen). The pair sits side by side with a gap of 6% of the side. By default it is
// centred on the picture's horizontal centre with its bottom edge 2% of the picture's height above the
// picture's bottom, like the sticks on a radio. Matt asked for much more compact gimbals on 2026-12-19; they
// were 20% before, then 12%, and he settled on 10%. Matt asked to drag them about on 2026-12-20: stickPos
// holds the pair's centre as fractions of the picture, so it survives a resize and the video-size grip, and
// the pair is kept inside the picture whatever was stored.
function stickLayout(pic) {
  const side = Math.min(pic.h * 0.1, pic.w * 0.2), gap = side * 0.06, pw = side * 2 + gap;
  let cx = pic.x + pic.w / 2, cy = pic.y + pic.h - pic.h * 0.02 - side / 2;
  if (stickPos) { cx = pic.x + stickPos.fx * pic.w; cy = pic.y + stickPos.fy * pic.h; }
  cx = Math.max(pic.x + pw / 2, Math.min(pic.x + pic.w - pw / 2, cx));
  cy = Math.max(pic.y + side / 2, Math.min(pic.y + pic.h - side / 2, cy));
  return { pic, side, gap, pw, cx, cy };
}
function drawSticks() {
  const w = stickCv.clientWidth, h = stickCv.clientHeight, dpr = devicePixelRatio || 1;
  const show = STICKS_ON && !!rec && w > 0 && h > 0;
  const trail = show ? sticksNow() : null;
  const lay = show ? stickLayout(pictureRect(w, h)) : null;
  const key = show ? [w, h, dpr, lay.pic.x, lay.pic.y, lay.pic.w, lay.pic.h, lay.cx.toFixed(1), lay.cy.toFixed(1), trail ? `${T.toFixed(2)},${trail.length},${trail.at(-1).t}` : "none"].join("|") : "off";
  if (key === stickKey) return;
  stickKey = key;
  stickGeom = lay;
  const pw = Math.round(w * dpr), ph = Math.round(h * dpr);
  if (stickCv.width !== pw || stickCv.height !== ph) { stickCv.width = pw; stickCv.height = ph; }
  const ctx = stickCv.getContext("2d");
  ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
  ctx.clearRect(0, 0, w, h);
  stickHit.hidden = !show;
  if (!show) return;
  const { side, gap } = lay, left = lay.cx - lay.pw / 2, y = lay.cy - side / 2;
  gimbal(ctx, left, y, side, trail, "lx", "ly");
  gimbal(ctx, left + side + gap, y, side, trail, "rx", "ry");
  Object.assign(stickHit.style, { left: `${left}px`, top: `${y}px`, width: `${lay.pw}px`, height: `${side}px` });
}
new ResizeObserver(() => drawSticks()).observe(stickCv);
video.addEventListener("loadedmetadata", () => drawSticks());

$("axis").onchange = (e) => { AX.mode = e.target.value; buildCharts(); };

// ------------------------------------------------------------------ readout with sparklines
// Each cell: the value now, and a sparkline of the last SPARK_S seconds with time compressed
// progressively (asinh), so the last couple of seconds take most of the width.
const SPARK_S = 30, SPARK_K = 1.5;
const CELLS = [
  { key: "thrPct", src: "bb", label: "throttle", d: 0, unit: "%", color: "--play", lo: 0, hi: 100, ch: 4 },
  { key: "v", src: "bb", label: "volts", d: 2, color: "--landing", ch: 5 },
  { key: "a", src: "bb", label: "amps", d: 1, color: "--knock", lo: 0, ch: 5 },
  { key: "g", src: "bb", label: "peak g", d: 1, color: "--crash", lo: 0, ch: 4 },
  { key: "z", src: "bb", label: "Z g (+1 upright)", tile: "Z g", d: 2, color: "--accent", lo: -1.2, hi: 1.2, ch: 5 },
  { key: "rq", src: "tx", label: "RQly %", d: 0, color: "--turtle", lo: 0, hi: 100, ch: 3 },
  { key: "rssi", src: "tx", label: "1RSS dBm", d: 0, color: "--info", ch: 4 },
  { key: "fm", label: "mode (radio)", tile: "mode", ch: 5 },
  { key: "pack", label: "pack", ch: 2 },
];
function buildReadout() {
  $("readout").innerHTML = CELLS.map((c, i) => `<div><b id="ro-${i}">-</b><span>${c.label}</span>${c.src ? `<canvas id="sp-${i}" class="spark"></canvas>` : ""}</div>`).join("");
  CELLS.forEach((c, i) => tiles.source($("readout").children[i], c.key));
}
// The value of a cell at T, as the readout prints it, or null.
function cellValue(c) {
  if (c.key === "pack") return pack ? pack.pack : null;
  if (c.key === "fm") { const d = tele.tx.find((d) => T >= d.t[0] && T <= d.t.at(-1)); return d ? at(d.fm, d.t, T) : null; }
  const s = tele.flat?.[c.src];
  // no row of this log at T (disarmed, between arms): at() alone would give the next arm's first row
  if (!s || !window.workbenchTiles.covered(s.t, s[c.key], T, c.src === "bb" ? 0.5 : 2)) return null;
  const v = at(s[c.key], s.t, T);
  return v == null ? null : (+v).toFixed(c.d) + (c.unit || "");
}
function readout() {
  const f = tele.flat;
  CELLS.forEach((c, i) => {
    const val = cellValue(c);
    const el = $(`ro-${i}`); if (el.textContent !== String(val ?? "-")) el.textContent = val ?? "-";
    if (c.src) spark($(`sp-${i}`), c, f && f[c.src]);
  });
}
// k thickens the line and the dot: 1 in the readout, more on a large tile.
function spark(cv, c, s, k = 1) {
  const w = cv.clientWidth, h = cv.clientHeight, dpr = devicePixelRatio;
  const bw = Math.round(w * dpr), bh = Math.round(h * dpr);
  if (cv.width !== bw || cv.height !== bh) { cv.width = bw; cv.height = bh; }
  const ctx = cv.getContext("2d"); ctx.setTransform(dpr, 0, 0, dpr, 0, 0); ctx.clearRect(0, 0, w, h);
  if (!s || !s.t.length) return;
  const i0 = lowerBound(s.t, T - SPARK_S), i1 = lowerBound(s.t, T + 0.001);
  if (i1 - i0 < 2) return;
  const full = Math.asinh(SPARK_S / SPARK_K);
  const px = (t) => w * (1 - Math.asinh(Math.max(0, T - t) / SPARK_K) / full);
  let lo = c.lo, hi = c.hi;
  if (lo == null || hi == null) {
    let mn = Infinity, mx = -Infinity;
    for (let i = i0; i < i1; i++) { const v = s[c.key][i]; if (v != null) { if (v < mn) mn = v; if (v > mx) mx = v; } }
    if (lo == null) lo = mn; if (hi == null) hi = mx;
    if (hi - lo < 1e-6) { hi += 0.5; lo -= 0.5; }
  }
  const py = (v) => h - 2 * k - ((v - lo) / (hi - lo)) * (h - 4 * k);
  ctx.strokeStyle = "#2c343c"; ctx.lineWidth = 1;   // guides at 1, 5 and 10 s ago
  for (const g of [1, 5, 10]) { const x = Math.round(px(T - g)) + 0.5; ctx.beginPath(); ctx.moveTo(x, 0); ctx.lineTo(x, h); ctx.stroke(); }
  ctx.strokeStyle = css(c.color); ctx.lineWidth = 1.2 * k; ctx.beginPath();
  let pen = false;
  for (let i = i0; i < i1; i++) {
    const v = s[c.key][i];
    if (v == null) { pen = false; continue; }
    const x = px(s.t[i]), y = py(Math.max(lo, Math.min(hi, v)));
    pen ? ctx.lineTo(x, y) : ctx.moveTo(x, y); pen = true;
  }
  ctx.stroke();
  const v = s[c.key][i1 - 1];
  if (v != null) { ctx.fillStyle = css(c.color); ctx.beginPath(); ctx.arc(w - 2 * k, py(Math.max(lo, Math.min(hi, v))), 2 * k, 0, 7); ctx.fill(); }
}

// ------------------------------------------------------------------ graph tiles (card 5.7)
// The readout cells dragged onto the video (tiles.js). A tile shows what its cell shows, and hides where there is no
// reading: no clip on screen, or for a graph, no row of its log at T (disarmed, no log).
function tileReading(c) {
  if (!rec) return null;
  const v = cellValue(c);
  return v === null || v === "" ? null : String(v);
}
const tiles = window.workbenchTiles.createController({
  host: video.parentElement,
  cells: CELLS,
  picture: () => pictureRect(video.clientWidth, video.clientHeight),
  read: tileReading,
  draw: (cv, c, k) => spark(cv, c, tele.flat?.[c.src], k),
});
new ResizeObserver(() => tiles.frame()).observe(video);
video.addEventListener("loadedmetadata", () => tiles.frame());

// ------------------------------------------------------------------ events
const derivedKind = (k) => Number(B.events.some((e) => e.label === k && e.derived));
function drawFilters() {
  // Anam's kinds first, in the order they occur, then the two the page derives.
  const kinds = [...new Set(B.events.map((e) => e.label))].sort((a, b) => derivedKind(a) - derivedKind(b));
  $("filters").innerHTML = "";
  for (const k of kinds) {
    const e = B.events.find((x) => x.label === k);
    const l = document.createElement("label");
    l.innerHTML = `<input type="checkbox" ${hidden.has(k) ? "" : "checked"}><span style="color:${evColor(e)}">${esc(k)}</span> <span class="muted">${B.events.filter((x) => x.label === k).length}</span>`;
    l.querySelector("input").onchange = (ev) => { ev.target.checked ? hidden.delete(k) : hidden.add(k); drawEvents(); drawStrip(); charts.forEach((c) => c.redraw(false)); };
    $("filters").append(l);
  }
}

function drawEvents() {
  const ol = $("events"); ol.innerHTML = "";
  for (const e of B.events) {
    if (hidden.has(e.label)) continue;
    const li = document.createElement("li"); li._e = e;
    if (e.derived) li.classList.add("derived");
    const f = B.flights.find((x) => x.id === e.flight_id);
    const g = e.values?.peak_g ?? e.values?.g;
    const at = flightTime(f, e.t), ft = f?.pack ? FT.brief(at) : "";
    li.innerHTML = `<span class="t">${ft ? `P${esc(f.pack)} ${ft}` : fmt(e.t)}</span><span class="dot" style="background:${evColor(e)}"></span>
      <span class="ti">${esc(e.label)} <small>${ft ? fmt(e.t) : `p${esc(f?.pack ?? "?")}`}${g ? `, ${esc(g)} g` : ""} &middot; ${esc(e.title)}</small></span>
      <button class="link" title="Copy a link to this moment">&#x1F517;</button>`;
    li.title = [e.title, e.detail, e.note].filter(Boolean).join("\n\n");
    li.onclick = (ev) => {
      if (ev.target.classList.contains("link")) {
        // an Anam event is named by its id; a derived one has no Anam id, so it names the blackbox log it came from
        const who = e.derived ? `derived from blackbox log ${e.log_id}, not an Anam event` : e.id;
        copyText(refText(e.t - 3, e.t + 3) + `\nEvent: ${e.label}, ${e.title} (${who})${at ? `, flight time ${FT.text(at)}` : ""}`, "Event reference"); return;
      }
      seek(e.t - 3, true); // 3 s of lead-in
    };
    ol.append(li);
  }
}

let curLi = null;
function markCurrentEvent() {
  let best = null;
  for (const li of $("events").children) { if (li._e.t <= T + 0.05) best = li; else break; }
  if (best !== curLi) {
    curLi?.classList.remove("current"); best?.classList.add("current"); curLi = best;
    // Scroll the list alone: scrollIntoView would also move the side panel and the page.
    if (best && !video.paused) {
      const ol = $("events");
      if (best.offsetTop < ol.scrollTop) ol.scrollTop = best.offsetTop;
      else if (best.offsetTop + best.offsetHeight > ol.scrollTop + ol.clientHeight) ol.scrollTop = best.offsetTop + best.offsetHeight - ol.clientHeight;
    }
  }
}

// [ and ] step through the list by position from the event they last landed on, so two events less than
// 0.5 s apart (a crash, then the disarm) are both stopped on. After any other move they start from T.
let lastJump = null;
function jumpEvent(dir) {
  const ev = B.events.filter((e) => !hidden.has(e.label));
  const from = lastJump && Math.abs(T - lastJump.at) < 0.5 ? ev.indexOf(lastJump.e) : -1;
  const i = from >= 0 ? from + dir : dir > 0 ? ev.findIndex((e) => e.t - 3 > T + 0.5) : ev.findLastIndex((e) => e.t - 3 < T - 0.5);
  const e = ev[i];
  if (!e) return;
  lastJump = { e, at: e.t - 3 };
  seek(e.t - 3, !video.paused);
}

// ------------------------------------------------------------------ bottom timeline: whole session, and the clip on screen
let stripScale = null;
function drawStrip() {
  const el = $("strip");
  const t0 = Math.min(...B.flights.map((f) => f.start), ...B.clips.map((r) => r.start)) - 20;
  const t1 = Math.max(...B.flights.map((f) => f.end), ...B.clips.map((r) => r.start + (r.duration_s || 0))) + 20;
  if (!(t1 > t0)) { el.innerHTML = ""; stripScale = null; return; } // no flight and no clip: nothing to draw
  const W = 1000, H = 56, X = (t) => ((t - t0) / (t1 - t0)) * W;
  stripScale = { t0, t1, X };
  let s = `<svg viewBox="0 0 ${W} ${H}" preserveAspectRatio="none">`;
  for (const r of B.clips) s += `<rect x="${X(r.start)}" y="2" width="${X(r.start + (r.duration_s || 0)) - X(r.start)}" height="8" fill="#3a4550"/>`;
  for (const f of B.flights) s += `<text x="${X(f.start) + 2}" y="54" fill="#8b96a1" font-size="9">pack ${esc(f.pack)}</text>`;
  for (const b of B.blackbox) {
    const turtle = B.events.some((e) => e.log_id === b.id && e.kind === "turtle");
    s += `<rect x="${X(b.start)}" y="13" width="${Math.max(1.5, X(b.start + b.duration_s) - X(b.start))}" height="12" fill="${turtle ? css("--turtle") : "#4a90d9"}" opacity=".8"/>`;
  }
  for (const e of B.events) {
    if (hidden.has(e.label)) continue;
    const big = e.label === "crash";
    s += `<rect x="${X(e.t) - (big ? 1.5 : 0.75)}" y="${big ? 28 : 31}" width="${big ? 3 : 1.5}" height="${big ? 15 : 10}" fill="${evColor(e)}"${e.derived ? ' opacity=".6"' : ""}/>`;
  }
  s += `<rect id="strip-span" x="0" y="0" width="0" height="${H}" fill="rgba(255,224,102,0.22)"/><rect id="strip-head" x="0" y="0" width="2" height="${H}" fill="${css("--play")}"/></svg>`;
  el.innerHTML = s;
  scrubber(el, (fx) => t0 + fx * (t1 - t0));
}
function stripHead() { const h = document.getElementById("strip-head"); if (h && stripScale) h.setAttribute("x", stripScale.X(T) - 1); }

// the clip row: the whole clip on screen (or the pack, if there is no clip), with seconds marked
function clipSpan() {
  if (rec) return [rec.start, rec.start + (rec.duration_s || 0), rec.path.split("/").pop()];
  if (pack) return [pack.start - 10, pack.end + 10, `pack ${pack.pack}, no video`];
  return null;
}
let clipKey = null;
function drawClipRow() {
  const el = $("cliprow"); const sp = clipSpan();
  if (!sp) { el.innerHTML = ""; clipKey = null; return; }
  const [c0, c1, name] = sp;
  if (!(c1 > c0)) { el.innerHTML = ""; clipKey = null; return; } // a clip with no length has no ticks to draw, and no end to stop at
  const W = 1000, H = 40, X = (t) => ((t - c0) / (c1 - c0)) * W;
  const key = `${name}|${[...hidden].join()}`;
  if (key !== clipKey) {
    clipKey = key;
    let s = `<svg viewBox="0 0 ${W} ${H}" preserveAspectRatio="none"><rect x="0" y="10" width="${W}" height="14" fill="#232b33"/>`;
    for (const b of B.blackbox) {
      if (b.start + b.duration_s < c0 || b.start > c1) continue;
      s += `<rect x="${X(b.start)}" y="10" width="${Math.max(1, X(b.start + b.duration_s) - X(b.start))}" height="14" fill="#4a90d9" opacity=".55"/>`;
    }
    for (let t = Math.ceil((c0 - (rec ? rec.start : c0)) / 30) * 30; ; t += 30) {
      const abs = (rec ? rec.start : c0) + t; if (abs > c1) break;
      s += `<rect x="${X(abs)}" y="24" width="1" height="5" fill="#8b96a1"/><text x="${X(abs) + 2}" y="38" fill="#8b96a1" font-size="9">${rec ? t + " s" : fmt(abs, 0)}</text>`;
    }
    for (const e of B.events) {
      if (hidden.has(e.label) || e.t < c0 || e.t > c1) continue;
      s += `<rect x="${X(e.t) - 1}" y="4" width="2" height="22" fill="${evColor(e)}"${e.derived ? ' opacity=".6"' : ""}/>`;
    }
    s += `<text x="4" y="8" fill="#8b96a1" font-size="8">${esc(name)}</text><rect id="clip-span" x="0" y="0" width="0" height="${H}" fill="rgba(255,224,102,0.22)"/><rect id="clip-head" x="0" y="0" width="2" height="${H}" fill="${css("--play")}"/></svg>`;
    el.innerHTML = s;
    scrubber(el, (fx) => c0 + fx * (c1 - c0));
  }
  const h = document.getElementById("clip-head"); if (h) h.setAttribute("x", X(T) - 1);
  const sp2 = document.getElementById("clip-span");
  if (sp2) { if (SPAN) { const a = Math.max(0, X(SPAN.a)), b = Math.min(W, X(SPAN.b)); sp2.setAttribute("x", a); sp2.setAttribute("width", Math.max(0, b - a)); } else sp2.setAttribute("width", 0); }
}
function drawSpans() {
  const s1 = document.getElementById("strip-span");
  if (s1 && stripScale) { if (SPAN) { s1.setAttribute("x", stripScale.X(SPAN.a)); s1.setAttribute("width", Math.max(1, stripScale.X(SPAN.b) - stripScale.X(SPAN.a))); } else s1.setAttribute("width", 0); }
  drawClipRow(); charts.forEach((c) => c.redraw(false));
  $("spaninfo").textContent = SPAN ? `span ${fmt(SPAN.a)} to ${fmt(SPAN.b)} (${(SPAN.b - SPAN.a).toFixed(1)} s)` : "";
  $("copy-span").disabled = !SPAN;
}
function setSpan(a, b) {
  SPAN = a == null ? null : { a: Math.min(a, b), b: Math.max(a, b) };
  if (SPAN && SPAN.b - SPAN.a < 0.1) SPAN = null;
  drawSpans();
}

// drag to scrub: seeks follow the pointer, at most every 60 ms; playback resumes on release if it was playing
let drag = null;
function scrubber(el, toT) {
  const tip = $("tip");
  const fx = (ev) => { const r = el.getBoundingClientRect(); return Math.max(0, Math.min(1, (ev.clientX - r.left) / r.width)); };
  el.onpointermove = (ev) => {
    const t = toT(fx(ev));
    tip.hidden = false; tip.textContent = short(t); tip.style.left = `${ev.clientX}px`; tip.style.top = `${el.getBoundingClientRect().top - 22}px`;
    if (drag && drag.el === el && drag.span) { setSpan(drag.a, t); return; }
    if (drag && drag.el === el && performance.now() - drag.last > 60) { drag.last = performance.now(); seek(t, false); }
  };
  el.onpointerleave = () => { if (!drag) tip.hidden = true; };
  el.onpointerdown = (ev) => {
    el.setPointerCapture(ev.pointerId);
    if (ev.shiftKey) { drag = { el, span: true, a: toT(fx(ev)) }; return; }
    drag = { el, wasPlaying: !video.paused, last: 0 };
    video.pause(); seek(toT(fx(ev)), false);
  };
  el.onpointercancel = () => { drag = null; tip.hidden = true; };
  el.onpointerup = (ev) => {
    if (!drag) return;
    if (drag.span) { setSpan(drag.a, toT(fx(ev))); drag = null; tip.hidden = true; if (SPAN) seek(SPAN.a, false); return; }
    const was = drag.wasPlaying; drag = null; tip.hidden = true;
    seek(toT(fx(ev)), was);
  };
}

// ------------------------------------------------------------------ map and notes
let map = null;
function drawMap() {
  if (map) { map.remove(); map = null; }
  const site = B.site; if (!site && !B.markers) { $("map").hidden = true; return; }
  $("map").hidden = false;
  map = L.map("map", { attributionControl: true, zoomControl: false });
  L.tileLayer("https://tile.openstreetmap.org/{z}/{x}/{y}.png", { maxZoom: 19, attribution: "&copy; OpenStreetMap" }).addTo(map);
  const pts = [];
  if (site) { L.circleMarker([site.lat, site.lon], { radius: 5, color: "#5fb3ff" }).bindTooltip(esc(site.name)).addTo(map); pts.push([site.lat, site.lon]); }
  for (const m of B.markers?.markers || []) {
    L.circleMarker([m.lat, m.lon], { radius: 5, color: m.kind === "pilot" ? "#ffe066" : "#adb5bd" }).bindTooltip(esc(m.label)).addTo(map); pts.push([m.lat, m.lon]);
  }
  const pp = B.session.pilot_position;
  if (pp) { L.circleMarker([pp.lat, pp.lon], { radius: 7, color: "#ffe066", fillOpacity: 0.8 }).bindTooltip("pilot, this session").addTo(map); pts.push([pp.lat, pp.lon]); }
  const box = B.markers?.box;
  if (box) map.fitBounds([[box[1], box[0]], [box[3], box[2]]]); else if (pts.length) map.setView(pts[0], 17);
  L.control.attribution({ prefix: "No GPS on the craft: site and pilot only" }).addTo(map);
}

function drawNotes() {
  const s = B.session, site = B.site;
  $("summary").innerHTML = `<p><b>${esc(s.title)}</b>, ${esc(site?.name ?? s.site_id)}. ${fmt(Date.parse(s.at) / 1000, 0)} to ${s.ended_at ? fmt(Date.parse(s.ended_at) / 1000, 0) : "?"}.
    ${B.flights.length} packs, ${B.blackbox.length} arms, ${B.clips.length} clips.</p><p>${esc(s.summary)}</p><p class="muted">${esc(s.conditions)}</p>${s.note ? `<p class="muted">${esc(s.note)}</p>` : ""}`;
  $("findings").innerHTML = B.findings.map((f) => `<li><b>${esc(f.title)}</b><br><span class="muted">${esc(f.statement)}</span></li>`).join("") || "<li class=muted>None</li>";
}

function toast(msg) { const d = document.createElement("div"); d.className = "toast"; d.textContent = msg; document.body.append(d); setTimeout(() => d.remove(), 2500); }

// ------------------------------------------------------------------ controls
$("play").onclick = () => (video.paused ? (rec ? video.play() : seek(T, true)) : video.pause());
$("back").onclick = () => seek(T - 2, !video.paused);
$("fwd").onclick = () => seek(T + 2, !video.paused);
$("prev-ev").onclick = () => jumpEvent(-1);
$("next-ev").onclick = () => jumpEvent(1);
// A new source resets playbackRate to defaultPlaybackRate, so set both, and
// keep the choice across clips and visits.
const setRate = (r) => {
  video.defaultPlaybackRate = r;
  video.playbackRate = r;
  $("rate").value = String(r);
  try {
    localStorage.setItem("wb.rate", String(r));
  } catch {
    // storage may be off; the choice still holds for this page
  }
};
$("rate").onchange = (e) => setRate(+e.target.value);
{
  let saved = null;
  try {
    saved = localStorage.getItem("wb.rate");
  } catch {
    // storage may be off
  }
  if (saved && [...$("rate").options].some((o) => o.value === saved)) setRate(+saved);
}
{
  let saved = null;
  try {
    saved = localStorage.getItem("wb.videoVersion");
  } catch {
    // storage may be off
  }
  if (saved) preferredVersion = saved;
}
$("vidver").onchange = (e) => {
  preferredVersion = e.target.value || "original";
  try {
    localStorage.setItem("wb.videoVersion", preferredVersion);
  } catch {
    // storage may be off; the choice still holds for this page
  }
  e.target.blur();
  if (!rec) return;
  const ver = effectiveVersion(rec);
  if (ver === activeVersion) return;
  const wasPlaying = !video.paused;
  loadClipSource(rec, ver, wasPlaying);
};
// The choice is remembered like the speed; on unless it was switched off.
const setSticks = (on) => {
  STICKS_ON = on;
  $("sticks").checked = on;
  stickKey = null;
  drawSticks();
  try {
    localStorage.setItem("wb.sticks", on ? "1" : "0");
  } catch {
    // storage may be off; the choice still holds for this page
  }
};
$("sticks").onchange = (e) => {
  setSticks(e.target.checked);
  e.target.blur(); // so the keys work again
};
{
  let saved = null;
  try {
    saved = localStorage.getItem("wb.sticks");
  } catch {
    // storage may be off
  }
  if (saved === "0") setSticks(false);
}
// ------------------------------------------------------------------ motor sound (rung 7.3)
// A simulation from the blackbox, never a recording: motorsound.js plays the chosen four-motor voice with each motor's
// shaft rate from the eRPM (or, with none in the log, from the motor command) at the page's session time T. This page
// only passes T and the pack's blackbox series in on every update, and says where the sound comes from.
const motor = window.workbenchMotor.createController(() => soundNote());
const MOTOR_NOTES = {
  erpm: "Simulated from the blackbox eRPM. Not a recording.",
  command: "Simulated from the motor command, not eRPM (this log has none). Not a recording.",
  nopoles: "Simulated from the motor command, not eRPM (this log does not give its motor poles). Not a recording.",
  none: "Simulated from the blackbox. Not a recording.",
  mixed: "Simulated from the blackbox eRPM, and from the motor command in the arms where the eRPM is sparse. Not a recording.",
  sparse: "Simulated from the motor command, not eRPM (this log's eRPM is too sparse to follow). Not a recording.",
};
let motorNoteKey = null;
function soundNote() {
  const on = $("motor-sound").checked;
  const key = !on ? "off" : motor.failed() ? "failed" : motor.waiting() ? "waiting" : window.workbenchMotor.motorSource(tele.flat?.bb);
  if (key === motorNoteKey) return;
  motorNoteKey = key;
  $("motor-note").textContent = key === "off" ? "" : key === "waiting" ? "Click or press a key to let the browser start the sound." : key === "failed" ? "The sound could not start in this browser." : MOTOR_NOTES[key];
}
// Silent unless the video is playing a clip, with data to play (not buffering or stalled), and T is inside an arm; a seek lands
// without a glide. While the video waits for data its currentTime does not move, so the sound would otherwise drone on.
let videoStalled = false;
function soundFrame() {
  const playing = !!rec && !video.paused && !videoStalled && video.readyState >= 3;
  motor.frame(tele.flat?.bb, T, playing);
  soundNote();
  if (B) zoom.frame(T, playing);
}
const keepMotor = (key, value) => {
  try {
    localStorage.setItem(key, value);
  } catch {
    // storage may be off; the choice still holds for this page
  }
};
for (const ev of ["waiting", "stalled"]) video.addEventListener(ev, () => { videoStalled = true; soundFrame(); });
for (const ev of ["playing", "canplay", "seeked"]) video.addEventListener(ev, () => { videoStalled = false; soundFrame(); });
$("motor-sound").onchange = (e) => {
  motor.setEnabled(e.target.checked); // inside the click, so the browser lets the sound start
  keepMotor("wb.motorSound", e.target.checked ? "1" : "0");
  soundFrame();
  e.target.blur(); // so the keys work again
};
$("motor-tone").onchange = (e) => {
  motor.setTone(e.target.value); // inside the gesture, so the new voice may start
  keepMotor("wb.motorTone", e.target.value);
  soundNote();
  e.target.blur(); // so the keys work again
};
$("motor-vol").oninput = (e) => {
  motor.setVolume(+e.target.value);
  keepMotor("wb.motorVol", e.target.value);
};
{
  let on = null;
  let vol = null;
  try {
    on = localStorage.getItem("wb.motorSound");
    vol = localStorage.getItem("wb.motorVol");
    const tone = localStorage.getItem("wb.motorTone");
    if (tone && [...$("motor-tone").options].some((o) => o.value === tone)) $("motor-tone").value = tone;
  } catch {
    // storage may be off
  }
  if (vol !== null && vol !== "" && Number.isFinite(+vol) && +vol >= 0 && +vol <= 1) $("motor-vol").value = vol;
  motor.setVolume(+$("motor-vol").value);
  motor.setTone($("motor-tone").value);
  // Off by default. A page that remembers "on" waits for the first click or key, which the browser requires.
  if (on === "1") { $("motor-sound").checked = true; motor.setEnabled(true); }
  for (const ev of ["pointerdown", "keydown"]) addEventListener(ev, () => setTimeout(soundNote, 0), true);
  soundNote();
}
// ------------------------------------------------------------------ Zoom sound (card 7.2)
// The recording itself, not a simulation: zoomsound.js plays its stereo mix at the same session time T, in place of the
// goggles' own track.
const ZOOM_TIP = $("zoom-wrap").title;
const ZOOM_VOL_TIP = $("zoom-vol").title;
let zoomPref = false;
const syncZoomUI = (state) => {
  const wrap = $("zoom-wrap");
  const box = $("zoom");
  const vol = $("zoom-vol");
  const none = state === "none";
  const gap = state === "gap";
  box.disabled = none;
  vol.disabled = none;
  box.checked = !none && zoomPref;
  wrap.classList.toggle("unavailable", none || gap);
  if (none) {
    wrap.title = "This session has no Zoom recording placed on the radio clock.";
    vol.removeAttribute("title");
  } else if (gap) {
    wrap.title = "No Zoom recording at this moment.";
    vol.removeAttribute("title");
  } else {
    wrap.title = ZOOM_TIP;
    vol.title = ZOOM_VOL_TIP;
  }
};
const zoom = window.workbenchZoom.createController(
  $("zoom-audio"),
  video,
  (text) => { $("zoom-note").textContent = text; },
  syncZoomUI,
);
// The video is between moments, or has no picture: the sound waits.
for (const ev of ["seeking", "emptied"]) video.addEventListener(ev, () => zoom.hold());
video.addEventListener("play", () => zoom.retry());
$("zoom").onchange = (e) => {
  zoomPref = e.target.checked;
  zoom.setEnabled(zoomPref);
  keepMotor("wb.zoom", zoomPref ? "1" : "0");
  soundFrame();
  e.target.blur(); // so the keys work again
};
$("zoom-vol").oninput = (e) => {
  zoom.setVolume(+e.target.value);
  keepMotor("wb.zoomVol", e.target.value);
};
{
  let on = null;
  let vol = null;
  try {
    on = localStorage.getItem("wb.zoom");
    vol = localStorage.getItem("wb.zoomVol");
  } catch {
    // storage may be off
  }
  if (vol !== null && vol !== "" && Number.isFinite(+vol) && +vol >= 0 && +vol <= 1) $("zoom-vol").value = vol;
  zoom.setVolume(+$("zoom-vol").value);
  if (on === "1") { zoomPref = true; $("zoom").checked = true; zoom.setEnabled(true); }
}
// The pair's place is kept like the choice above, as "fx,fy" under wb.sticksPos (fractions of the picture,
// four places). Nothing stored, or a bad value, means the default place.
const saveSticksPos = () => {
  try {
    if (stickPos) localStorage.setItem("wb.sticksPos", `${stickPos.fx.toFixed(4)},${stickPos.fy.toFixed(4)}`);
    else localStorage.removeItem("wb.sticksPos");
  } catch {
    // storage may be off; the place still holds for this page
  }
};
{
  let saved = null;
  try {
    saved = localStorage.getItem("wb.sticksPos");
  } catch {
    // storage may be off
  }
  const [fx, fy] = (saved ?? "").split(",").map(Number);
  if (saved && [fx, fy].every((v) => Number.isFinite(v) && v >= 0 && v <= 1)) stickPos = { fx, fy };
}
// A press on the pair becomes a drag after DRAG_SLOP px of travel (the grip's pattern, below). The place is
// stored once, when the gesture ends. Double-click puts the pair back at the default place.
{
  let drag = null;
  const end = (e) => {
    if (!drag || (e && e.pointerId !== drag.id)) return;
    const moved = drag.moved;
    drag = null;
    stickHit.classList.remove("drag");
    if (moved) saveSticksPos();
  };
  stickHit.addEventListener("pointerdown", (e) => {
    if (e.button !== 0 || !stickGeom || drag) return;
    drag = { id: e.pointerId, x: e.clientX, y: e.clientY, cx: stickGeom.cx, cy: stickGeom.cy, moved: false };
    stickHit.setPointerCapture(e.pointerId);
    e.preventDefault();
  });
  stickHit.addEventListener("pointermove", (e) => {
    if (!drag || e.pointerId !== drag.id || !stickGeom) return;
    if (!(e.buttons & 1)) return end();
    const dx = e.clientX - drag.x, dy = e.clientY - drag.y;
    if (!drag.moved && Math.hypot(dx, dy) < DRAG_SLOP) return;
    if (!drag.moved) {
      drag.moved = true;
      stickHit.classList.add("drag");
    }
    const { pic } = stickGeom;
    stickPos = { fx: (drag.cx + dx - pic.x) / pic.w, fy: (drag.cy + dy - pic.y) / pic.h };
    drawSticks(); // clamps it to the picture; the stored fractions follow the clamp below
    if (stickGeom) stickPos = { fx: (stickGeom.cx - pic.x) / pic.w, fy: (stickGeom.cy - pic.y) / pic.h };
  });
  stickHit.addEventListener("pointerup", end);
  stickHit.addEventListener("pointercancel", end);
  stickHit.addEventListener("lostpointercapture", end);
  stickHit.addEventListener("dblclick", () => {
    stickPos = null;
    saveSticksPos();
    drawSticks();
  });
}
// The video box fits the window by default: the CSS caps its height at 100dvh less --chrome, and --chrome
// is measured below from the real layout (262 px in the CSS until the first measure). Dragging the grip on
// its bottom edge sets its height in pixels; the width follows at 3:2 and never passes the column.
// Double-click, or Home, goes back to fit. The choice is remembered like the speed (a deliberate size
// bigger than fit is kept as it is). The sticks canvas follows through its ResizeObserver.
const vbox = document.querySelector(".video-wrap");
const vgrip = $("vsize");
const stageEl = vbox.parentElement;
const BOX_MIN = 160; // also the floor of the CSS fit (max(160px, ...) in app.css)
const DRAG_SLOP = 3; // pixels the pointer must travel before a press on the grip is a drag
const CHROME_SLACK = 12;
const boxMax = () => Math.max(BOX_MIN, Math.floor(((stageEl.clientWidth || 0) * 2) / 3));
let boxFixed = false; // a hand-set height is in force; false means fit
const updateGrip = () => {
  const h = Math.round(vbox.getBoundingClientRect().height);
  const text = boxFixed ? `${h} px` : "fit";
  vgrip.setAttribute("aria-valuenow", String(h));
  vgrip.setAttribute("aria-valuemin", String(BOX_MIN));
  vgrip.setAttribute("aria-valuemax", String(boxMax()));
  vgrip.setAttribute("aria-valuetext", text);
  vgrip.title = `Video size: ${text}. Drag to resize. Double-click or Home to fit the window. Up and Down keys when focused.`;
};
// h in pixels, or null for fit. Nothing is stored here; saveBoxH does that, once per gesture.
const applyBoxH = (h) => {
  boxFixed = h !== null;
  if (boxFixed) vbox.style.setProperty("--box-h", `${Math.round(Math.min(boxMax(), Math.max(BOX_MIN, h)))}px`);
  else vbox.style.removeProperty("--box-h");
  updateGrip();
};
const saveBoxH = () => {
  try {
    if (boxFixed) localStorage.setItem("wb.videoH", String(Math.round(vbox.getBoundingClientRect().height)));
    else localStorage.removeItem("wb.videoH");
  } catch {
    // storage may be off; the choice still holds for this page
  }
};
{
  let drag = null;
  const end = (e) => {
    if (!drag || (e && e.pointerId !== drag.id)) return;
    const moved = drag.moved;
    drag = null;
    vgrip.classList.remove("drag");
    if (moved) saveBoxH();
  };
  vgrip.addEventListener("pointerdown", (e) => {
    if (e.button !== 0 || drag) return;
    drag = { id: e.pointerId, y: e.clientY, h: vbox.getBoundingClientRect().height, moved: false };
    vgrip.setPointerCapture(e.pointerId);
    e.preventDefault();
  });
  vgrip.addEventListener("pointermove", (e) => {
    if (!drag || e.pointerId !== drag.id) return;
    if (!(e.buttons & 1)) return end();
    const dy = e.clientY - drag.y;
    if (!drag.moved && Math.abs(dy) < DRAG_SLOP) return;
    if (!drag.moved) {
      drag.moved = true;
      vgrip.classList.add("drag");
    }
    applyBoxH(drag.h + dy);
  });
  vgrip.addEventListener("pointerup", end);
  vgrip.addEventListener("pointercancel", end);
  vgrip.addEventListener("lostpointercapture", end);
  vgrip.addEventListener("dblclick", () => {
    applyBoxH(null);
    saveBoxH();
  });
  vgrip.addEventListener("keydown", (e) => {
    if (e.metaKey || e.ctrlKey || e.altKey) return;
    const step = e.shiftKey ? 80 : 20;
    const now = vbox.getBoundingClientRect().height;
    if (e.key === "ArrowUp") applyBoxH(now - step);
    else if (e.key === "ArrowDown") applyBoxH(now + step);
    else if (e.key === "Home") applyBoxH(null);
    else return;
    saveBoxH();
    e.preventDefault();
    e.stopPropagation();
  });
}
{
  let saved = null;
  try {
    saved = localStorage.getItem("wb.videoH");
  } catch {
    // storage may be off
  }
  const h = Number(saved);
  if (saved && Number.isFinite(h) && h >= BOX_MIN) applyBoxH(h);
}
// --chrome is what the page needs on screen besides the box: the box's top offset in the page, the rows
// under it, the fixed timeline footer, and a little slack. None of these depends on the box's height, so
// the observer below cannot loop. It watches the header, the help panel, the transport rows and the footer
// (they change when the help opens or a row wraps), and the window.
const setChrome = () => {
  const box = vbox.getBoundingClientRect();
  const rows = document.querySelectorAll(".stage .transport");
  const last = rows.length ? rows[rows.length - 1].getBoundingClientRect().bottom : box.bottom;
  const foot = document.querySelector(".timeline");
  const px = Math.ceil(box.top + window.scrollY + (last - box.bottom) + (foot ? foot.offsetHeight : 0) + CHROME_SLACK);
  stageEl.style.setProperty("--chrome", `${px}px`);
  // The side panel runs from where it starts in the page, level with the stage (it is sticky, so its own
  // rectangle moves with the scroll; the stage's does not), to the timeline.
  const aside = document.querySelector("aside");
  if (aside) {
    const top = stageEl.getBoundingClientRect().top + window.scrollY;
    const h = Math.max(240, Math.floor(window.innerHeight - top - (foot ? foot.offsetHeight : 0) - CHROME_SLACK));
    aside.style.setProperty("--aside-h", `${h}px`);
  }
  map?.invalidateSize(); // the panel's scrollbar can come or go with its height, changing the map's width
  updateGrip();
};
{
  const ro = new ResizeObserver(setChrome);
  for (const el of document.querySelectorAll("header, #help, .stage .transport, .timeline")) ro.observe(el);
  new ResizeObserver(updateGrip).observe(vbox);
  window.addEventListener("resize", setChrome);
  setChrome();
}
$("help-btn").onclick = () => ($("help").hidden = !$("help").hidden);
$("mark-in").onclick = () => setSpan(T, SPAN ? Math.max(SPAN.b, T + 0.1) : T + 5);
$("mark-out").onclick = () => setSpan(SPAN ? Math.min(SPAN.a, T - 0.1) : T - 5, T);
$("clear-span").onclick = () => setSpan(null);
$("loop").onchange = (e) => (LOOP = e.target.checked);
$("copy-span").onclick = () => SPAN && copyText(refText(SPAN.a, SPAN.b), "Span reference");
$("copy-now").onclick = () => copyText(refText(T), "Moment reference");
$("refs-close").onclick = () => ($("refs").hidden = true);
document.addEventListener("keydown", (e) => {
  if (document.body.classList.contains("studio-mode")) return;
  if (e.target.tagName === "SELECT" || e.target.tagName === "INPUT" || e.target.tagName === "TEXTAREA") return;
  const k = e.key;
  if (k === " ") { e.preventDefault(); $("play").click(); }
  else if (k === "ArrowLeft") seek(T - (e.shiftKey ? 10 : 2), !video.paused);
  else if (k === "ArrowRight") seek(T + (e.shiftKey ? 10 : 2), !video.paused);
  else if (k === ",") { video.pause(); seek(T - 1 / 60, false); }
  else if (k === ".") { video.pause(); seek(T + 1 / 60, false); }
  else if (k === "[") jumpEvent(-1);
  else if (k === "]") jumpEvent(1);
  else if (k === "i") $("mark-in").click();
  else if (k === "o") $("mark-out").click();
  else if (k === "Escape") setSpan(null);
  else if (k === "c") (SPAN ? $("copy-span") : $("copy-now")).click();
  else if ((k === "g" || k === "G") && !e.metaKey && !e.ctrlKey && !e.altKey) $("sticks").click();
  else if (k === "f") { const s = $("axis"); s.value = s.value === "focus" ? "linear" : "focus"; s.onchange({ target: s }); }
});
window.addEventListener("hashchange", () => {
  const h = new URLSearchParams(location.hash.slice(1));
  if (h.get("s") && h.get("s") !== B?.session.id) openSession(h.get("s"), h.get("t"));
  else if (h.get("t")) { const t = parseT(h.get("t")); if (t && Math.abs(t - T) > 1) seek(t, false); }
});
window.addEventListener("resize", () => { const w = $("charts").clientWidth; charts.forEach((c) => c.setSize({ width: w, height: c.height })); placePlayheads(); clipKey = null; });


window.wbExplorer = {
  getState: () => ({
    sessionId: B?.session?.id || "",
    recordingId: rec?.id || B?.clips?.[0]?.id || "",
    clipTime: rec ? Math.max(0, T - rec.start) : 0,
  }),
  refreshVersions: async () => {
    if (!B?.session?.id) return;
    try {
      const fresh = await getJSON(`/api/session?id=${encodeURIComponent(B.session.id)}`);
      const byIdMap = new Map((fresh.recordings || []).map((r) => [r.id, r.versions || []]));
      for (const r of B.recordings || []) {
        r.versions = byIdMap.get(r.id) || [];
      }
      if (rec) syncVersionControl(rec);
    } catch {
      // Ignore transient refresh failures.
    }
  },
};

init().then(() => requestAnimationFrame(tick)).catch((e) => { document.body.insertAdjacentHTML("afterbegin", `<p style="color:#f66;padding:16px">${esc(e)}</p>`); });
