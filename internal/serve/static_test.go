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
// The 2026-12 review fixes change app.js only (hash above): a pack load that finishes late no longer
// overwrites the telemetry, Anam text is escaped before it enters the page, a clip with no duration_s
// no longer loops, fmt rounds before it formats, a new session clears the old charts, telemetry and
// span, a failed video clears the loading overlay, an empty arm adds no NaN time, and a cancelled
// scrub releases the scrubber.
func TestPageIsPinned(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]string{
		"app.css":    "0dfe893759a3d581917567aeae4f9cd7c8afe04986c3e5ffc082f8858ec99e61",
		"app.js":     "8345d9955ca1e171fd04441a8c7af47c2e4cde821cba7684d14371f4c1fea542",
		"lanes.js":   "5b1e1dca7a17616c73d0165b4905561eb083f632ffe1d2341369f19e3b5fd91b",
		"index.html": "4f5986489fda6b649771d62e31a79edcc84ea0c615b04684e74f6ecac57fd681"} {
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
	for path, code := range map[string]int{"/": 200, "/static/app.js": 200, "/static/app.css": 200, "/static/lanes.js": 200, "/static/../embed.go": 404, "/missing": 404} {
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
