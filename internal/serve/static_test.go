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
func TestPageIsPinned(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]string{
		"app.css":    "d08c935c849ba40cf0f109d802a58c2a6ecfd33db3c7305d1b66ff69182d3e35",
		"app.js":     "3c8f25928d3d1fa599a339edb7b39b964e8e333e010793f298fb003c28d1615f",
		"lanes.js":   "5b1e1dca7a17616c73d0165b4905561eb083f632ffe1d2341369f19e3b5fd91b",
		"index.html": "5d42cb1eeb5dcef28eb17ff7064720ba2790cc176626579efecf15ffd9286310"} {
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
