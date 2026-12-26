// The pure layout rules of static/tiles.js (card 5.7). Run by tiles_test.go, or: node internal/serve/testdata/tiles.test.js
"use strict";
const assert = require("node:assert/strict");
global.window = {};
require("../static/tiles.js");
const { parse, serialise, place, keep, move, size, dropped, inside, fontPx, covered } = window.workbenchTiles;

const keys = ["v", "a", "pack"];
const good = { x: 0.1, y: 0.8, w: 0.25, h: 0.05, o: 0.5 };
for (const text of [null, undefined, "", "not json", "null", "7", '"v"', "[]", "{}"]) assert.deepEqual(parse(text, keys), {}, `${text}`);
assert.deepEqual(parse(JSON.stringify({ v: good, other: good }), keys), { v: good }, "a key that names no cell is dropped");
for (const bad of [null, 4, {}, { ...good, x: -0.1 }, { ...good, y: 1.5 }, { ...good, w: 0 }, { ...good, h: 0 }, { ...good, w: "0.2" }, { ...good, y: null }]) {
  assert.deepEqual(parse(JSON.stringify({ v: bad, a: good }), keys), { a: good }, JSON.stringify(bad));
}
for (const o of [undefined, -1, 2, "1"]) assert.equal(parse(JSON.stringify({ v: { ...good, o } }), keys).v.o, 1, `opacity ${o}`);
assert.equal(parse(JSON.stringify({ v: { ...good, o: 0 } }), keys).v.o, 0);
assert.deepEqual(parse(serialise({ v: good }), keys), { v: good });

// A picture with bars above and below it in its box.
const pic = { x: 0, y: 50, w: 900, h: 600 };
const near = (a, b, what) => {
  for (const k of Object.keys(b)) assert.ok(Math.abs(a[k] - b[k]) < 1e-9, `${what}: ${k} ${a[k]} want ${b[k]}`);
};
const r = place(pic, good);
near(r, { x: 90, y: 530, w: 225, h: 30 }, "place");
near(keep(pic, r), { x: 0.1, y: 0.8, w: 0.25, h: 0.05 }, "keep");
// The same fractions at half the size.
near(place({ x: 0, y: 25, w: 450, h: 300 }, good), { x: 45, y: 265, w: 112.5, h: 15 }, "resized video");
near(place(pic, { ...good, x: 1, y: 1 }), { x: 675, y: 620 }, "kept inside");
near(place({ x: 0, y: 0, w: 100, h: 100 }, { x: 0, y: 0, w: 0.01, h: 0.01 }), { w: 60, h: 14 }, "smallest");
near(place({ x: 0, y: 0, w: 40, h: 10 }, good), { x: 0, y: 0, w: 40, h: 10 }, "a picture smaller than the smallest tile");

near(move(pic, r, 10, -10), { x: 100, y: 520, w: 225, h: 30 }, "move");
near(move(pic, r, -500, 500), { x: 0, y: 620 }, "move stops at the edges");

near(size(pic, r, "se", 25, 10), { x: 90, y: 530, w: 250, h: 40 }, "se");
near(size(pic, r, "nw", -10, -20), { x: 80, y: 510, w: 235, h: 50 }, "nw keeps the bottom right");
near(size(pic, r, "ne", 5, -10), { x: 90, y: 520, w: 230, h: 40 }, "ne");
near(size(pic, r, "sw", -5, 10), { x: 85, y: 530, w: 230, h: 40 }, "sw");
near(size(pic, r, "se", -999, -999), { x: 90, y: 530, w: 60, h: 14 }, "not below the smallest");
near(size(pic, r, "se", 9999, 9999), { x: 90, y: 530, w: 810, h: 120 }, "not past the picture");
near(size(pic, r, "nw", -9999, -9999), { x: 0, y: 50, w: 315, h: 510 }, "nor past its top left");

// Stored fractions stay in range after a corner is pushed to the far edges, so a reload keeps the tile.
const odd = { x: 0.1, y: 0.3, w: 700.3, h: 466.87 };
const full = keep(odd, size(odd, size(odd, place(odd, good), "nw", -1e4, -1e4), "se", 1e4, 1e4));
assert.ok(parse(serialise({ v: { ...full, o: 1 } }), keys).v, JSON.stringify(full));

near(dropped(pic, 450, 350, { w: 0.25, h: 0.05 }), { x: 0.375, y: 0.475, w: 0.25, h: 0.05 }, "dropped at the middle");
near(dropped(pic, 0, 50, { w: 0.25, h: 0.05 }), { x: 0, y: 0 }, "dropped at a corner");

assert.equal(inside(pic, 0, 50), true);
assert.equal(inside(pic, 900, 650), true);
for (const [x, y] of [[-1, 100], [901, 100], [10, 49], [10, 651]]) assert.equal(inside(pic, x, y), false, `${x},${y}`);

assert.equal(fontPx(1000, 40, 5, 5, true), 40 * 0.68, "height sets the text");
assert.ok(fontPx(100, 100, 8, 4, true) < 100 * 0.68, "a narrow tile shrinks it");
assert.ok(fontPx(100, 100, 4, 5, false) > fontPx(100, 100, 4, 5, true), "no chart leaves more room");
assert.equal(fontPx(450, 30, 8, 4, true), 2 * fontPx(225, 15, 8, 4, true), "it scales with the tile");

// Two arms joined as app.js joins them: one empty row just after the first, then nothing until the second.
const ts = [10, 10.04, 10.09, 20, 20.04];
const vs = [1, 2, null, 3, 4];
for (const [t, want] of [[9.9, false], [10, true], [10.06, true], [10.09, false], [10.3, false], [15, false], [19.9, false], [20, true], [20.5, true], [21, false]]) {
  assert.equal(covered(ts, vs, t, 0.5), want, `at ${t}`);
}
assert.equal(covered([], [], 1, 0.5), false);
console.log("tiles: all assertions passed");
