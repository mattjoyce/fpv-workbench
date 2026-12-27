package serve

import (
	"crypto/sha256"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/serve/static"
)

// TestPageIsPinned catches an unplanned change to the embedded page. Rung 6.1
// adds cache-only heat strips alongside the version 1 explorer. The session
// notes keep to the left column so the sticky events panel does not cover them.
// The speed menu gains 0.75 and its choice survives a new clip and a reload.
// Rung 5.3 adds the stick overlay: a centred pair of gimbals on a canvas over the video, drawn
// from the blackbox stick commands, with a Sticks checkbox and the G key.
// Rung 5.5 sizes the video box: it fits the window by default, a grip on its bottom edge resizes it (kept as
// wb.videoH), and the gimbals are much more compact (10% of the picture's height).
// Rung 5.6 makes arm and disarm events from the blackbox logs (derived: true, grey, in the list, filters,
// chart markers, strip and [ ] jumping) and lets the stick pair be dragged, its place kept as wb.sticksPos.
// The 2026-12 review fixes change app.js only (hash above): a pack load that finishes late no longer
// overwrites the telemetry, Anam text is escaped before it enters the page, a clip with no duration_s
// no longer loops, fmt rounds before it formats, a new session clears the old charts, telemetry and
// span, a failed video clears the loading overlay, an empty arm adds no NaN time, and a cancelled
// scrub releases the scrubber.
// Rung 4.4 (app.js only): an Anam disarm for a log replaces the page's derived one as an Anam arm does, and
// turtle-flip has the turtle colour.
// Rung 7.3 adds the motor sound: motorsound.js (the trainer's four-motor engine and its controller, a new pinned file), a
// toggle, volume and note beside the sticks toggle in index.html, a rule in app.css, and in app.js the wiring (the pack
// keeps the motor commands, eRPM and poles; every update hands the session time to the controller).
// Rung 5.3b (app.js only): the throttle gimbal takes thr_stick, the command with the log's throttle curve undone,
// and thr where a log states no curve.
// Rung 7.2 adds the Zoom sound: zoomsound.js (a new pinned file) plays the recording's stereo mix in step with the
// video and mutes the goggle track, with a checkbox, volume and note in index.html and the wiring in app.js.
// Rung 6.5b adds the video version switcher (app.js, index.html): when a clip has cached cleaned versions, a video dropdown beside speed switches between Original and each cleaned profile at the same moment (remembered as wb.videoVersion).
// Rung 5.7 adds the graph tiles: tiles.js (a new pinned file) lets a readout cell be dragged onto the video as a
// one-line tile (name, chart, value), moved, sized, faded and removed, kept as wb.tiles; app.js hands it the
// readings and draws its charts, app.css styles it and index.html's help says how.
func TestPageIsPinned(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]string{
		"app.css": "471bc15c1892d7b60ae3f7e907bfc687d8a93a623fad022f7d3623da68d9aca8",
		// A sound recording is no clip (app.js only): the page plays and draws B.clips.
		// Motor tone (app.js, index.html, motorsound.js): a voice matched to the 12 Dec recording, and a choice of voice.
		"app.js":        "603803f149f3b95b954d1a1881d4796b211046fd56d0ab1c5fd624770bdfa9e3",
		"zoomsound.js":  "093128fd2790cc8d33c06b04c630a612951e58f7e744ec5525ebb1abb104ba19",
		"lanes.js":      "5b1e1dca7a17616c73d0165b4905561eb083f632ffe1d2341369f19e3b5fd91b",
		"tiles.js":      "b2468f3dd65bfd0237a5437ebb34d18411acf0985f1d08f310287942176be0a6",
		"motorsound.js": "e0f030401e454448e6c54d3a7d04b2617f27b387205049d9b2195360d9994919",
		"index.html":    "6c20144ef34352e1f4ef5ed8c1055db3063ff3bd2780fca7122b1939cb4fb1fd"} {
		b, err := static.Files.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if got := fmt.Sprintf("%x", sha256.Sum256(b)); got != want {
			t.Errorf("%s %s", name, got)
		}
	}
}
func TestStaticRoutes(t *testing.T) {
	t.Parallel()
	h := newHandler(slog.New(slog.NewTextHandler(io.Discard, nil)))
	for path, code := range map[string]int{"/": 200, "/static/app.js": 200, "/static/app.css": 200, "/static/lanes.js": 200, "/static/motorsound.js": 200, "/static/zoomsound.js": 200, "/static/tiles.js": 200, "/static/../embed.go": 404, "/missing": 404} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != code {
			t.Errorf("%s %d", path, w.Code)
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("HEAD", "/", nil))
	if w.Body.Len() != 0 || w.Header().Get("Content-Length") == "" {
		t.Fatal("HEAD")
	}
}
