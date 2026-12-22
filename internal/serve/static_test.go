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
func TestPageIsPinned(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]string{
		"app.css": "fd424843549001e30338dc8c03ded5b66b041b668c11bf214eb9a8f552d4ddaa",
		// A sound recording is no clip (app.js only): the page plays and draws B.clips.
		// Motor tone (app.js, index.html, motorsound.js): a voice matched to the 12 Dec recording, and a choice of voice.
		"app.js":        "3b75c4b6c62d93aa77755b60b6341fa01bcc96a035f0b376f4a68bf16a0115d8",
		"lanes.js":      "5b1e1dca7a17616c73d0165b4905561eb083f632ffe1d2341369f19e3b5fd91b",
		"motorsound.js": "512223d108dc2fc54f751babb680baf7c94af0828e535d294f553162f5af65a5",
		"index.html":    "ac8ce6784b03e1f7921b00220531549493b7584102ff57b663fef73da66215c2"} {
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
	for path, code := range map[string]int{"/": 200, "/static/app.js": 200, "/static/app.css": 200, "/static/lanes.js": 200, "/static/motorsound.js": 200, "/static/../embed.go": 404, "/missing": 404} {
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
