// Source-relative lanes are placed here using the bundle's current starts.
(() => {
  let generation = 0;
  let pending = null;

  function color(lane, value) {
    const level = Math.max(0, Math.min(1, (value - lane.lo) / (lane.hi - lane.lo)));
    if (lane.bad === "none") return `hsl(205 55% ${25 + 50 * level}%)`;
    const concern = lane.bad === "low" ? 1 - level : level;
    return `hsl(${120 * (1 - concern)} 65% 48%)`;
  }

  // Reduce bins to one value per pixel column so the worst second always shows:
  // min where low is bad, max where high is bad, mean otherwise.
  function columns(part, t0, t1, width) {
    const worst = new Array(width).fill(null);
    const counts = new Array(width).fill(0);
    const scale = width / (t1 - t0);
    for (const [i, value] of part.v.entries()) {
      if (value === null) continue;
      const left = (part.start + i * part.bin - t0) * scale;
      const first = Math.max(0, Math.floor(left));
      const last = Math.min(width - 1, Math.max(first, Math.ceil(left + part.bin * scale) - 1));
      for (let x = first; x <= last; x++) {
        const current = worst[x];
        if (current === null) worst[x] = value;
        else if (part.bad === "low") worst[x] = Math.min(current, value);
        else if (part.bad === "high") worst[x] = Math.max(current, value);
        else worst[x] = current + value;
        counts[x]++;
      }
    }
    if (part.bad === "none") {
      for (const [x, count] of counts.entries()) if (count) worst[x] /= count;
    }
    return worst;
  }

  function draw(panel, sources, bundle, scrubber) {
    const groups = new Map();
    const starts = [Date.parse(bundle.session.at) / 1000];
    const ends = [Date.parse(bundle.session.ended_at ?? bundle.session.at) / 1000];
    for (const source of sources) {
      starts.push(source.start);
      for (const lane of source.lanes) {
        ends.push(source.start + lane.v.length * source.bin_s);
        if (!groups.has(lane.key)) groups.set(lane.key, []);
        groups.get(lane.key).push({ ...lane, start: source.start, bin: source.bin_s, id: source.id });
      }
    }
    const t0 = Math.min(...starts);
    const t1 = Math.max(t0 + 1, ...ends);
    for (const lanes of groups.values()) {
      const lane = lanes[0];
      const row = document.createElement("div");
      row.className = "lane-row";
      const label = document.createElement("div");
      label.className = "lane-label";
      const direction = lane.bad === "none" ? "blue intensity shows value" : `red is ${lane.bad}`;
      label.textContent = `${lane.label} (${lane.unit}) · ${lane.lo} to ${lane.hi} · ${direction}`;
      const canvas = document.createElement("canvas");
      canvas.width = 2000;
      canvas.height = 20;
      canvas.className = "lane-strip";
      canvas.setAttribute("role", "img");
      canvas.setAttribute("aria-label", `${lane.label} over the session, ${lane.unit}`);
      const ctx = canvas.getContext("2d");
      if (!ctx) continue;
      for (const part of lanes) {
        for (const [x, value] of columns(part, t0, t1, canvas.width).entries()) {
          if (value === null) continue;
          ctx.fillStyle = color(part, value);
          ctx.fillRect(x, 0, 1, canvas.height);
        }
      }
      canvas.addEventListener("pointermove", (event) => {
        const rect = canvas.getBoundingClientRect();
        const time = t0 + (event.clientX - rect.left) / rect.width * (t1 - t0);
        const readings = [];
        for (const part of lanes) {
          const second = Math.floor((time - part.start) / part.bin);
          const value = part.v[second];
          if (value != null) readings.push(`${part.id} +${second * part.bin}s · ${value.toFixed(2)} ${part.unit}`);
        }
        canvas.title = readings.join("\n") || "No reading";
      });
      scrubber(canvas, (fraction) => t0 + fraction * (t1 - t0));
      row.append(label, canvas);
      panel.append(row);
    }
    if (!groups.size) panel.textContent = "No cached lanes for this session.";
  }

  async function load(bundle, scrubber) {
    const current = ++generation;
    pending?.abort();
    const controller = new AbortController();
    pending = controller;
    const panel = document.getElementById("lanes");
    panel.textContent = "Loading lanes…";
    const facts = [...bundle.radio, ...bundle.blackbox, ...bundle.recordings];
    let failures = 0;
    const sources = await Promise.all(facts.map(async (fact) => {
      try {
        const response = await fetch(`/api/v2/lanes?id=${encodeURIComponent(fact.id)}`, { signal: controller.signal });
        if (response.status === 404) return null;
        if (!response.ok) throw new Error(`Lanes request failed (${response.status})`);
        const source = await response.json();
        if (source.schema !== "workbench.lanes/1") throw new Error("Unknown lanes schema");
        return { ...source, start: fact.start };
      } catch (error) {
        if (error.name !== "AbortError") failures++;
        return null;
      }
    }));
    if (current !== generation) return;
    panel.replaceChildren();
    draw(panel, sources.filter(Boolean), bundle, scrubber);
    if (failures) {
      const message = document.createElement("p");
      message.className = "muted small";
      message.textContent = `${failures} lane requests failed. Reload to retry.`;
      panel.append(message);
    }
  }

  window.workbenchLanes = { load };
})();
