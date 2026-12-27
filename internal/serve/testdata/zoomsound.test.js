import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import vm from "node:vm";

const src = fs.readFileSync(path.join(import.meta.dirname, "../static/zoomsound.js"), "utf8");
const sandbox = { window: {}, performance: { now: () => 0 } };
vm.runInNewContext(src, sandbox);
const { createController } = sandbox.window.workbenchZoom;

function fakeAudio() {
  let attr = null;
  return {
    paused: true,
    readyState: 4,
    duration: 100,
    currentTime: 0,
    playbackRate: 1,
    volume: 1,
    seeking: false,
    set src(v) { attr = v; },
    get src() { return attr; },
    getAttribute(k) { return k === "src" ? attr : null; },
    removeAttribute(k) { if (k === "src") attr = null; },
    load() {},
    pause() { this.paused = true; },
    play() { this.paused = false; return Promise.resolve(); },
    addEventListener() {},
  };
}

const notes = [];
const states = [];
const video = { muted: false, playbackRate: 1 };
const ctl = createController(fakeAudio(), video, (t) => notes.push(t), (s) => states.push(s));

// No Zoom recording in session: state becomes "none", no inline "no zoom" note.
ctl.setEnabled(true);
ctl.setRecordings([]);
ctl.frame(10, false);
assert.equal(states.at(-1), "none");
assert.equal(notes.at(-1), "");
assert.equal(video.muted, false);

// Session with a placed Zoom recording covering [100, 160):
const rec = { kind: "sound", audio_url: "/audio/abc", timing: { basis: "synced" }, start: 100, duration_s: 60 };
ctl.setRecordings([rec]);
assert.equal(states.at(-1), "ready");

// Outside recording window: state becomes "gap", still no inline "no zoom" note.
ctl.frame(50, false);
assert.equal(states.at(-1), "gap");
assert.equal(notes.at(-1), "");
assert.equal(video.muted, true);

// Inside recording window: state becomes "ready", stereo mix note shown.
ctl.frame(110, false);
assert.equal(states.at(-1), "ready");
assert.match(notes.at(-1), /^Zoom recording, stereo mix\./);

// Switching back to a session without recordings drops back to "none".
ctl.setRecordings([]);
assert.equal(states.at(-1), "none");
ctl.frame(10, false);
assert.equal(notes.at(-1), "");
