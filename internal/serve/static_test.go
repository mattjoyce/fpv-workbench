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

// TestPageIsPinned catches an unplanned change to the embedded page. app.js
// differs from today's page only by the W and Anam status line (card 5.1).
func TestPageIsPinned(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]string{
		"app.css":    "32ba30b7f41cf16ca786c9b3996dd963b2e9dd7b0c56ac5cee3e97f47561b994",
		"app.js":     "ee7da317a004f23e060d4c501e9fc01b392c572d9a000877ca2a20b3d1c5c4f9",
		"index.html": "282841638497f2a6a851f952df5a0fcd193088ea6a1a1eac27e684bf9aea7a92"} {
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
	for path, code := range map[string]int{"/": 200, "/static/app.js": 200, "/static/app.css": 200, "/static/../embed.go": 404, "/missing": 404} {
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
