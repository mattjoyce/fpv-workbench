// Flight time (card 5.8): how far into its pack a moment is, counted as the goggle OSD's timer counts it. That is the
// armed time of the pack added up over its arms, turtle arms included; it holds while disarmed and does not restart at
// each arm. It is worked out when shown and never stored, so a corrected placement leaves no old value behind.
(() => {
  const AFTER = 20; // seconds after the last arm that still belong to the pack, as the page's pack ranges have it
  const NEAR = 0.05; // a log's start and length are rounded, so its edges are this loose

  // at gives {s, armed, atLeast} for the moment t in a flight, or null before its first arm, after its end, or when it
  // has no blackbox arm. logs maps a log id to its blackbox fact. atLeast: an arm is missing or cut short, so the pack
  // may have flown longer than s. An arm that names a radio log is not counted: some are armed stretches and some are
  // blocked attempts, and the fact does not say which.
  function at(flight, logs, t) {
    const named = (flight?.arms || []).filter((a) => a.log_id?.startsWith("bblog:"));
    const arms = named.map((a) => logs.get(a.log_id)).filter((b) => Number.isFinite(b?.start) && Number.isFinite(b.duration_s));
    if (!arms.length) return null;
    let s = 0;
    let armed = false;
    let first = Infinity;
    let end = Number.isFinite(flight.end) ? flight.end : -Infinity;
    for (const b of arms) {
      const stop = b.start + b.duration_s;
      first = Math.min(first, b.start);
      end = Math.max(end, stop);
      s += Math.max(0, Math.min(t, stop) - b.start);
      if (t >= b.start - NEAR && t <= stop + NEAR) armed = true;
    }
    if (t < first - NEAR || t > end + AFTER) return null;
    const atLeast = flight.armed_s_complete === false || arms.length < named.length || arms.some((b) => b.complete === false && t > b.start + b.duration_s);
    return { s, armed, atLeast };
  }

  // mmss prints seconds as the OSD does, whole seconds passed: 0:37, 1:43.
  function mmss(s) {
    const whole = Math.max(0, Math.floor(s + 1e-3)); // a session time is a large float, so 37 can arrive as 36.9999998
    return `${Math.floor(whole / 60)}:${String(whole % 60).padStart(2, "0")}`;
  }

  // text is a flight time in words, for the copied references. Outside every known log of a pack with one missing or cut
  // short, the quad may still be armed, so only a complete pack says disarmed.
  function text(ft) {
    if (!ft) return "none";
    return `${ft.atLeast ? "at least " : ""}${mmss(ft.s)}${ft.armed || ft.atLeast ? "" : " (disarmed)"}`;
  }
  // brief is the same for the header, the list and the tips: a + stands for "at least".
  const brief = (ft) => (ft ? `${mmss(ft.s)}${ft.atLeast ? "+" : ""}` : "");

  window.workbenchFlightTime = { at, mmss, text, brief };
})();
