package serve

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/mattjoyce/fpv-workbench/internal/clean"
	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/ductileclient"
	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	"github.com/mattjoyce/fpv-workbench/internal/serve/static"
)

type handler func(http.ResponseWriter, *http.Request) error

type httpError struct {
	code int
	err  error
}

func (e httpError) Error() string            { return e.err.Error() }
func (e httpError) Unwrap() error            { return e.err }
func problem(code int, message string) error { return httpError{code, errors.New(message)} }

func boundary(log *slog.Logger, h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tracked := &response{ResponseWriter: w}
		if err := h(tracked, r); err != nil {
			code := http.StatusInternalServerError
			var he httpError
			if errors.As(err, &he) {
				code = he.code
			}
			if code >= 500 || tracked.started {
				log.Error("HTTP request failed", "path", r.URL.Path, "error", err)
			}
			if tracked.started {
				return
			}
			if err := sendJSON(tracked, r, code, map[string]string{"error": err.Error()}); err != nil {
				log.Error("HTTP error response failed", "error", err)
			}
		}
	}
}
func sendJSON(w http.ResponseWriter, r *http.Request, code int, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return send(w, r, code, "application/json", b)
}
func send(w http.ResponseWriter, r *http.Request, code int, kind string, b []byte) error {
	w.Header().Set("Content-Type", kind)
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(code)
	if r.Method == http.MethodHead {
		return nil
	}
	_, err := w.Write(b) //nolint:gosec,nolintlint // Dynamic bodies are marshaled JSON with application/json; HTML is a fixed embedded page.
	return err
}
func staticFile(w http.ResponseWriter, r *http.Request) error {
	name := strings.TrimPrefix(r.URL.Path, "/static/")
	if r.URL.Path == "/" {
		name = "index.html"
	}
	b, err := static.Files.ReadFile(name)
	if err != nil || strings.Contains(name, "/") {
		return problem(404, "not found")
	}
	kind := map[string]string{"index.html": "text/html; charset=utf-8", "app.js": "text/javascript", "app.css": "text/css", "lanes.js": "text/javascript", "motorsound.js": "text/javascript", "zoomsound.js": "text/javascript", "tiles.js": "text/javascript", "flighttime.js": "text/javascript", "studio.js": "text/javascript", "studio.css": "text/css"}[name]
	if kind == "" {
		return problem(404, "not found")
	}
	return send(w, r, 200, kind, b)
}
func newHandler(log *slog.Logger) http.Handler {
	return (&server{log: log, views: newHolder()}).handler()
}

// jobQueue is the part of the worker queue the handlers use.
type jobQueue interface {
	Do(context.Context, jobs.Job, bool) (jobs.Manifest, error)
	Down() bool
}

type server struct {
	store        *jobs.Store
	queue        jobQueue
	cfg          config.Config
	log          *slog.Logger
	views        *holder
	jobMgr       *jobManager
	ductile      *ductileclient.Client
	previewCache *clean.PreviewCache
	previewSem   chan struct{}
	// makes coalesces cache misses, so a clip that is being made is made and
	// then read once, not queued again by each request that asks for it.
	makes flights
}

func (s *server) handler() http.Handler {
	log := s.log
	return boundary(log, func(w http.ResponseWriter, r *http.Request) error {
		if r.URL.Path == "/api/v2/jobs" || strings.HasPrefix(r.URL.Path, "/api/v2/jobs/") {
			return s.jobsAPI(w, r)
		}
		if r.URL.Path == "/api/v2/profiles" || strings.HasPrefix(r.URL.Path, "/api/v2/profiles/") {
			return s.profilesAPI(w, r)
		}
		if strings.HasPrefix(r.URL.Path, "/api/v2/studio/") {
			return s.studioAPI(w, r)
		}
		if strings.HasPrefix(r.URL.Path, "/api/v2/queue/") {
			return s.queueAPI(w, r)
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			return problem(405, "method not allowed")
		}
		if r.URL.Path == "/" || strings.HasPrefix(r.URL.Path, "/static/") {
			return staticFile(w, r)
		}
		if strings.HasPrefix(r.URL.Path, "/video/") {
			return s.recording(w, r, servedVideo)
		}
		if strings.HasPrefix(r.URL.Path, "/audio/") {
			return s.recording(w, r, servedSound)
		}
		if r.URL.Path == "/api/v2/lanes" {
			return s.lanes(w, r)
		}
		switch apiPath(r.URL.Path) {
		case "/api/bb":
			return s.telemetry(w, r, typeBlackbox)
		case "/api/tx":
			return s.telemetry(w, r, typeRadio)
		case "/api/sessions":
			return s.sessions(w, r)
		case "/api/session":
			return s.session(w, r)
		}
		if r.URL.Path == "/api/status" || r.URL.Path == "/api/v1/status" {
			out := s.views.status()
			out["worker_down"] = s.queue != nil && s.queue.Down()
			return sendJSON(w, r, 200, out)
		}
		return problem(404, "not found")
	})
}

// response prevents a failed stream from starting a second response.
type response struct {
	http.ResponseWriter
	started bool
}

// WriteHeader records that the response has started before forwarding the status.
func (w *response) WriteHeader(code int)        { w.started = true; w.ResponseWriter.WriteHeader(code) }
func (w *response) Write(b []byte) (int, error) { w.started = true; return w.ResponseWriter.Write(b) }

// Flush forwards streaming flushes (e.g. SSE) to the underlying ResponseWriter.
func (w *response) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
