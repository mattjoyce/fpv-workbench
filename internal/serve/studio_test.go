package serve

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/clean"
	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/ductileclient"
	"github.com/mattjoyce/fpv-workbench/internal/grade"
)

func TestProfilesCRUDAndBuiltinGuard(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s := &server{
		log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		views: newHolder(),
		cfg:   config.Config{ProfilesDir: dir},
	}
	h := s.handler()

	// GET lists built-ins and writable=true.
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v2/profiles", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET profiles = %d: %s", w.Code, w.Body.String())
	}
	var listed struct {
		Writable bool              `json:"writable"`
		Profiles []profileResponse `json:"profiles"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if !listed.Writable || len(listed.Profiles) == 0 {
		t.Fatalf("unexpected profile list: %+v", listed)
	}

	// Cannot overwrite built-in profile.
	p := clean.DefaultProfileValues()
	p.ID = "natural"
	p.Label = "Hack"
	body, _ := json.Marshal(p)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v2/profiles", bytes.NewReader(body)))
	if w.Code != http.StatusConflict {
		t.Fatalf("overwrite builtin = %d, want 409", w.Code)
	}

	// Save custom profile.
	p.ID = "dawn-warm"
	p.Label = "Dawn Warm"
	p.Grade = grade.Spec{Saturation: 1.25, Warmth: 6}
	body, _ = json.Marshal(p)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v2/profiles", bytes.NewReader(body)))
	if w.Code != http.StatusOK {
		t.Fatalf("POST custom profile = %d: %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "dawn-warm.json")); err != nil {
		t.Fatalf("saved profile missing on disk: %v", err)
	}

	// Cannot delete built-in.
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/api/v2/profiles/natural", nil))
	if w.Code != http.StatusConflict {
		t.Fatalf("delete builtin = %d, want 409", w.Code)
	}

	// Delete custom profile.
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/api/v2/profiles/dawn-warm", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("DELETE custom profile = %d: %s", w.Code, w.Body.String())
	}
}

func TestQueueProxyEndpoints(t *testing.T) {
	t.Parallel()
	tokFile := filepath.Join(t.TempDir(), "api.token")
	if err := os.WriteFile(tokFile, []byte("secret-tok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var triggered []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			_ = json.NewEncoder(w).Encode(ductileclient.Healthz{Status: "ok", PluginsLoaded: 1})
		case "/jobs":
			_ = json.NewEncoder(w).Encode(ductileclient.JobListResponse{Jobs: []ductileclient.JobItem{}})
		case "/job-logs":
			_ = json.NewEncoder(w).Encode(ductileclient.JobLogListResponse{Logs: []ductileclient.JobLogItem{}})
		case "/plugin/workbench/clean", "/plugin/workbench/hash":
			if r.Header.Get("Authorization") != "Bearer secret-tok" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			triggered = append(triggered, r.URL.Path)
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(ductileclient.TriggerResponse{JobID: "j-1", Status: "queued"})
		case "/events":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("id: 1\nevent: job.completed\ndata: {\"job_id\":\"j-1\"}\n\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	s := &server{
		log:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		views:   newHolder(),
		cfg:     config.Config{QueueURL: upstream.URL, QueueTokenFile: tokFile},
		ductile: ductileclient.New(upstream.URL, tokFile),
	}
	h := s.handler()

	// Status reports available=true.
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v2/queue/status", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"available":true`) {
		t.Fatalf("queue status = %d: %s", w.Code, w.Body.String())
	}

	// Enqueue multi-profile clean.
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v2/queue/clean",
		strings.NewReader(`{"session":"2026-12-12-peace-park","clip":"rec:0123456789ab","profiles":["natural","punchy"]}`)))
	if w.Code != http.StatusAccepted {
		t.Fatalf("queue clean = %d: %s", w.Code, w.Body.String())
	}

	// Unknown profile rejected.
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v2/queue/clean",
		strings.NewReader(`{"session":"2026-12-12-peace-park","profiles":["does-not-exist"]}`)))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("unknown profile = %d, want 400", w.Code)
	}

	// Enqueue hash.
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v2/queue/hash",
		strings.NewReader(`{"session":"2026-12-12-peace-park","verify":true}`)))
	if w.Code != http.StatusAccepted {
		t.Fatalf("queue hash = %d: %s", w.Code, w.Body.String())
	}
	if len(triggered) != 3 {
		t.Fatalf("expected 3 triggered jobs, got %v", triggered)
	}

	// SSE proxy works through boundary wrapper.
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v2/queue/events", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "event: job.completed") {
		t.Fatalf("queue events = %d: %q", w.Code, w.Body.String())
	}
}

func TestStudioPreviewFrameEndpoint(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe not installed")
	}
	dir := t.TempDir()
	rel := "flights/2026-12-30-studio/evidence/video/clip.mov"
	src := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(src), 0o750); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(ffmpeg, "-y", "-f", "lavfi", "-i", "testsrc2=size=160x120:rate=30:duration=2",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", src)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generate test clip: %v (%s)", err, out)
	}

	views := newHolder()
	snap := &Snapshot{
		W:      1,
		ReadAt: time.Now(),
		facts: map[string][]fact{
			typeRecording: {{
				fields: fields{ID: "rec:abcdef012345", Path: rel, Kind: "video", SHA256: strings.Repeat("a", 64)},
			}},
		},
	}
	views.value.Store(&View{Snap: snap, Tools: Tools{FFmpeg: Tool{Path: ffmpeg, Version: "test"}}})

	s := &server{
		log:          slog.New(slog.NewTextHandler(io.Discard, nil)),
		views:        views,
		cfg:          config.Config{DataRoot: dir, FFmpeg: ffmpeg, FFprobe: ffprobe},
		previewCache: clean.NewPreviewCache(),
		previewSem:   make(chan struct{}, previewConcurrency),
	}
	h := s.handler()

	prof := clean.DefaultProfileValues()
	prof.ID = "preview"
	prof.Grade = grade.Spec{Saturation: 1.4, Warmth: 8}
	reqBody, _ := json.Marshal(previewFrameRequest{Recording: "rec:abcdef012345", T: 0.8, Profile: prof})

	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v2/studio/preview-frame", bytes.NewReader(reqBody)))
	if w.Code != http.StatusOK {
		t.Fatalf("preview-frame = %d: %s", w.Code, w.Body.String())
	}
	var resp struct {
		Width         int    `json:"width"`
		Height        int    `json:"height"`
		BeforeDataURL string `json:"before_data_url"`
		AfterDataURL  string `json:"after_data_url"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Width != 160 || resp.Height != 120 || !strings.HasPrefix(resp.BeforeDataURL, "data:image/jpeg;base64,") || !strings.HasPrefix(resp.AfterDataURL, "data:image/jpeg;base64,") {
		t.Fatalf("unexpected preview-frame response: %+v", resp)
	}
}
