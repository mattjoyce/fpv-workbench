// The flight time rules of static/flighttime.js (card 5.8). Run by flighttime_test.go, or: node internal/serve/testdata/flighttime.test.js
"use strict";
const assert = require("node:assert/strict");
global.window = {};
require("../static/flighttime.js");
const { at, mmss, text, brief } = window.workbenchFlightTime;

// Yeo Park, 1 January 2027: packs 2 and 3 as Anam holds them. The OSD read 0:37, 1:44 and 0:36 at the three moments
// below; the sums run up to 1 s behind it.
const logs = new Map([
  ["bblog:2", { start: 1798743749.65, duration_s: 297.8, complete: true }],
  ["bblog:3", { start: 1798744130.43, duration_s: 15.6, complete: true }],
  ["bblog:4", { start: 1798744147.436, duration_s: 5.7, complete: true }],
  ["bblog:5", { start: 1798744155.33, duration_s: 34.4, complete: true }],
  ["bblog:6", { start: 1798744196.18, duration_s: 4.3, complete: true }],
  ["bblog:7", { start: 1798744202.49, duration_s: 127.8, complete: true }],
]);
const flight = (...ids) => ({ arms: ids.map((id) => ({ log_id: id })), armed_s_complete: true });
const p2 = flight("bblog:2");
const p3 = flight("bblog:3", "bblog:4", "bblog:5", "bblog:6", "bblog:7");
const near = (got, want) => assert.ok(Math.abs(got - want) < 0.01, `${got} want ${want}`);

near(at(p2, logs, 1798743786.65).s, 37);
assert.equal(text(at(p2, logs, 1798743786.65)), "0:37");
near(at(p3, logs, 1798744202.49 + 43.1).s, 103.1);
assert.equal(text(at(p3, logs, 1798744202.49 + 43.1)), "1:43");
near(at(p3, logs, 1798744155.33 + 14).s, 35.3);
assert.equal(text(at(p3, logs, 1798744155.33 + 14)), "0:35");

// Between two arms the timer holds, and the order the arms are listed in does not matter.
near(at(p3, logs, 1798744193).s, 55.7);
assert.equal(text(at(p3, logs, 1798744193)), "0:55 (disarmed)");
near(at(flight("bblog:7", "bblog:5", "bblog:3", "bblog:6", "bblog:4"), logs, 1798744202.49 + 43.1).s, 103.1);

// Outside the pack there is none.
assert.equal(at(p2, logs, 1798743749), null);
assert.equal(at(p2, logs, 1798743749.65 + 297.8 + 21), null);
assert.equal(at(null, logs, 1798743786), null);
assert.equal(at({}, logs, 1798743786), null);
assert.equal(text(null), "none");
assert.equal(brief(null), "");

// A radio log in the arms list is not an arm. A blackbox log with no fact, a log cut short and a pack Anam calls
// incomplete all make the sum a lower bound.
assert.equal(at(flight("txlog:1"), logs, 1798743786.65), null);
assert.equal(text(at(flight("txlog:1", "bblog:2"), logs, 1798743786.65)), "0:37");
assert.equal(text(at(flight("bblog:x", "bblog:2"), logs, 1798743786.65)), "at least 0:37");
assert.equal(brief(at({ ...p2, armed_s_complete: false }, logs, 1798743786.65)), "0:37+");
const cut = new Map(logs).set("bblog:3", { start: 1798744130.43, duration_s: 15.6, complete: false });
assert.equal(at(p3, cut, 1798744135).atLeast, false, "inside the cut log the time is still right");
assert.equal(at(p3, cut, 1798744150).atLeast, true);

// A log cut short does not show a disarm, and the time holds as a lower bound to the flight's own end.
const full = { arms: [{ log_id: "bblog:3" }], armed_s_complete: false, end: 1798744130.43 + 137.5 };
assert.equal(text(at(full, cut, 1798744130.43 + 30)), "at least 0:15");
assert.equal(text(at(full, cut, 1798744130.43 + 130)), "at least 0:15");
assert.equal(at(full, cut, 1798744130.43 + 158), null);

assert.equal(mmss(36.9999998), "0:37");
assert.equal(mmss(59.9), "0:59");
assert.equal(mmss(600), "10:00");
