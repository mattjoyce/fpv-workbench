// Graph tiles (card 5.7): readout cells dragged onto the video, one line each (name, chart, value), moved, sized and
// faded, to lie over the OSD. This file holds the layout and the gestures; app.js hands it the picture, each cell's
// reading at the moment on screen and the chart drawing.
(() => {
  const STORE = "wb.tiles"; // one layout for every flight
  const MIN_W = 60;
  const MIN_H = 14;
  const NEW = { w: 0.26, h: 0.055, o: 1 }; // a new tile's size, as fractions of the picture, and its opacity
  const SLOP = 3; // pixels the pointer must travel before a press is a drag
  const clamp = (v, lo, hi) => Math.max(lo, Math.min(hi, v));
  const fraction = (v) => Number.isFinite(v) && v >= 0 && v <= 1;

  // The stored layout is {key: {x, y, w, h, o}}: the top left corner and the size as fractions of the picture, and the
  // background's opacity. An entry that is not all that is dropped, and so is a key that names no cell.
  function parse(text, keys) {
    let raw = null;
    try {
      raw = JSON.parse(text);
    } catch {
      return {};
    }
    const out = {};
    for (const key of keys) {
      const t = raw?.[key];
      if (!t || ![t.x, t.y, t.w, t.h].every(fraction) || !(t.w > 0 && t.h > 0)) continue;
      out[key] = { x: t.x, y: t.y, w: t.w, h: t.h, o: fraction(t.o) ? t.o : 1 };
    }
    return out;
  }
  const serialise = (layout) => JSON.stringify(layout, (_, v) => (typeof v === "number" ? Math.round(v * 1e4) / 1e4 : v));

  // Rectangles are pixels in the video box; pic is the part of it the picture fills. Every one is kept inside pic.
  function fit(pic, x, y, w, h) {
    const fw = clamp(w, Math.min(MIN_W, pic.w), pic.w);
    const fh = clamp(h, Math.min(MIN_H, pic.h), pic.h);
    return { x: clamp(x, pic.x, pic.x + pic.w - fw), y: clamp(y, pic.y, pic.y + pic.h - fh), w: fw, h: fh };
  }
  const place = (pic, t) => fit(pic, pic.x + t.x * pic.w, pic.y + t.y * pic.h, t.w * pic.w, t.h * pic.h);
  const keep = (pic, r) => ({
    x: clamp((r.x - pic.x) / pic.w, 0, 1),
    y: clamp((r.y - pic.y) / pic.h, 0, 1),
    w: clamp(r.w / pic.w, 0, 1),
    h: clamp(r.h / pic.h, 0, 1),
  });
  const move = (pic, r, dx, dy) => fit(pic, r.x + dx, r.y + dy, r.w, r.h);
  // One corner (nw, ne, sw or se) follows the pointer and the opposite one stays where it is.
  function size(pic, r, corner, dx, dy) {
    const minW = Math.min(MIN_W, pic.w);
    const minH = Math.min(MIN_H, pic.h);
    let x0 = r.x;
    let y0 = r.y;
    let x1 = r.x + r.w;
    let y1 = r.y + r.h;
    if (corner.includes("w")) x0 = clamp(x0 + dx, pic.x, x1 - minW);
    else x1 = clamp(x1 + dx, x0 + minW, pic.x + pic.w);
    if (corner.includes("n")) y0 = clamp(y0 + dy, pic.y, y1 - minH);
    else y1 = clamp(y1 + dy, y0 + minH, pic.y + pic.h);
    return { x: x0, y: y0, w: x1 - x0, h: y1 - y0 };
  }
  // A dropped tile is centred on the pointer, at the size t already has.
  function dropped(pic, px, py, t) {
    const { w, h } = place(pic, t);
    return keep(pic, fit(pic, px - w / 2, py - h / 2, w, h));
  }
  const inside = (pic, x, y) => x >= pic.x && x <= pic.x + pic.w && y >= pic.y && y <= pic.y + pic.h;

  // The text follows the tile's height, and shrinks where the width cannot take the name, the value and some chart.
  // The sum is in ems: the name is set at 0.72 em, the value is monospace, the rest is padding and gaps.
  const fontPx = (w, h, nameLength, valueCh, chart) => Math.min(h * 0.68, w / (nameLength * 0.42 + valueCh * 0.62 + (chart ? 2.5 : 0) + 1.6));

  // Is there a row at t, or no more than max seconds before it, with a value? Between arms the joined series hold one
  // empty row and then nothing until the next arm, whose first row is not a reading of the moment on screen.
  function covered(ts, vs, t, max) {
    let lo = 0;
    let hi = ts.length;
    while (lo < hi) {
      const mid = (lo + hi) >> 1;
      if (ts[mid] <= t) lo = mid + 1;
      else hi = mid;
    }
    return lo > 0 && t - ts[lo - 1] <= max && vs[lo - 1] != null;
  }

  // A press on el becomes a drag after SLOP px. press(event) returns null to leave the press alone, or {move, end};
  // end runs once, only after a drag, and released is true only when the button was let go (not on a cancel).
  function gesture(el, press) {
    let g = null;
    const end = (e, released) => {
      if (!g || e.pointerId !== g.id) return;
      const done = g;
      g = null;
      if (done.moved) done.end(e, released);
    };
    el.addEventListener("pointerdown", (e) => {
      if (e.button !== 0 || g) return;
      const handlers = press(e);
      if (!handlers) return;
      g = { ...handlers, id: e.pointerId, x: e.clientX, y: e.clientY, moved: false };
      el.setPointerCapture(e.pointerId);
      e.preventDefault();
    });
    el.addEventListener("pointermove", (e) => {
      if (!g || e.pointerId !== g.id) return;
      if (!(e.buttons & 1)) {
        end(e, false);
        return;
      }
      const dx = e.clientX - g.x;
      const dy = e.clientY - g.y;
      if (!g.moved && Math.hypot(dx, dy) < SLOP) return;
      g.moved = true;
      g.move(e, dx, dy);
    });
    el.addEventListener("pointerup", (e) => end(e, true));
    el.addEventListener("pointercancel", (e) => end(e, false));
    el.addEventListener("lostpointercapture", (e) => end(e, false));
  }

  // host is the video box, and cells the readout's. picture() is the picture's rectangle in the box, read(cell) the
  // value to show or null for no reading, and draw(canvas, cell, k) draws the chart with lines k times the readout's.
  function createController({ host, cells, picture, read, draw }) {
    const byKey = new Map(cells.map((c) => [c.key, c]));
    const nodes = new Map();
    let stored = null;
    try {
      stored = localStorage.getItem(STORE);
    } catch {
      // storage may be off
    }
    const layout = parse(stored, [...byKey.keys()]);
    const save = () => {
      try {
        localStorage.setItem(STORE, serialise(layout));
      } catch {
        // storage may be off; the tiles still hold for this page
      }
    };
    const point = (e) => {
      const box = host.getBoundingClientRect();
      return { x: e.clientX - box.left, y: e.clientY - box.top };
    };
    const over = (e) => {
      const p = point(e);
      return inside(picture(), p.x, p.y);
    };
    const nameOf = (c) => c.tile ?? c.label;

    function show(key) {
      const t = layout[key];
      const c = byKey.get(key);
      const node = nodes.get(key);
      const pic = picture();
      if (!(pic.w > 0 && pic.h > 0)) return;
      const r = place(pic, t);
      const at = [r.x, r.y, r.w, r.h, t.o].join();
      if (at !== node.at) {
        node.at = at;
        node.rect = r;
        Object.assign(node.el.style, {
          left: `${r.x}px`,
          top: `${r.y}px`,
          width: `${r.w}px`,
          height: `${r.h}px`,
          fontSize: `${fontPx(r.w, r.h, nameOf(c).length, c.ch, !!c.src)}px`,
        });
        node.el.style.setProperty("--a", String(t.o));
        node.el.classList.toggle("flip", r.y < 18); // no room above for the opacity slider
      }
      const value = read(c);
      node.el.classList.toggle("empty", value === null);
      if (value === null) return;
      if (node.value.textContent !== value) node.value.textContent = value;
      if (node.chart) draw(node.chart, c, clamp(node.rect.h / 24, 1, 4));
    }
    const frame = () => {
      for (const key of nodes.keys()) show(key);
    };

    function remove(key) {
      nodes.get(key).el.remove();
      nodes.delete(key);
      delete layout[key];
    }

    function build(key) {
      const c = byKey.get(key);
      const el = document.createElement("div");
      el.className = "tile empty";
      el.title = "Drag to move, a corner to size, off the picture to remove";
      const corners = ["nw", "ne", "sw", "se"].map((k) => `<i class="tile-corner ${k}" data-corner="${k}"></i>`).join("");
      el.innerHTML = `<span class="tile-name"></span>${c.src ? '<canvas class="tile-chart"></canvas>' : ""}<b class="tile-value"></b>${corners}<input type="range" class="tile-opacity" min="0" max="1" step="0.05" autocomplete="off" title="Tile opacity">`;
      el.querySelector(".tile-name").textContent = nameOf(c);
      const value = el.querySelector(".tile-value");
      value.style.minWidth = `${c.ch}ch`; // so the chart does not move as the digits change
      const slider = el.querySelector(".tile-opacity");
      slider.setAttribute("aria-label", `${nameOf(c)} tile opacity`);
      slider.value = String(layout[key].o);
      slider.addEventListener("input", () => {
        layout[key].o = Number(slider.value);
        show(key);
      });
      slider.addEventListener("change", () => {
        save();
        slider.blur(); // so the keys work again
      });
      slider.addEventListener("pointerup", () => slider.blur()); // a press that changes nothing sends no change
      gesture(el, (down) => {
        if (down.target === slider || !nodes.get(key).rect) return null;
        const corner = down.target.dataset.corner;
        const from = place(picture(), layout[key]);
        const off = (e) => !corner && !over(e);
        return {
          move: (e, dx, dy) => {
            const pic = picture();
            const r = corner ? size(pic, from, corner, dx, dy) : move(pic, from, dx, dy);
            layout[key] = { ...keep(pic, r), o: layout[key].o };
            el.classList.add("drag");
            el.classList.toggle("removing", off(e));
            show(key);
          },
          end: (e, released) => {
            el.classList.remove("drag", "removing");
            if (released && off(e)) remove(key);
            save();
          },
        };
      });
      nodes.set(key, { el, value, chart: el.querySelector(".tile-chart"), at: "", rect: null });
      host.append(el);
    }

    // A readout cell dragged onto the picture makes its tile, or brings the one it has to that place.
    function source(el, key) {
      el.classList.add("tile-source");
      el.title = "Drag onto the video to make a tile";
      gesture(el, () => {
        let ghost = null;
        return {
          move: (e) => {
            if (!ghost) {
              ghost = document.createElement("div");
              ghost.className = "tile-ghost";
              ghost.textContent = nameOf(byKey.get(key));
              document.body.append(ghost);
            }
            Object.assign(ghost.style, { left: `${e.clientX}px`, top: `${e.clientY}px` });
            ghost.classList.toggle("over", over(e));
          },
          end: (e, released) => {
            ghost.remove();
            if (!released || !over(e)) return;
            const p = point(e);
            const t = layout[key] ?? NEW;
            layout[key] = { ...dropped(picture(), p.x, p.y, t), o: t.o };
            if (!nodes.has(key)) build(key);
            save();
            show(key);
          },
        };
      });
    }

    for (const key of Object.keys(layout)) build(key);
    return { frame, source };
  }

  window.workbenchTiles = { createController, parse, serialise, place, keep, move, size, dropped, inside, fontPx, covered };
})();
