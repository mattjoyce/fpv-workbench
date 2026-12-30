package serve

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/clean"
	"github.com/mattjoyce/fpv-workbench/internal/ductileclient"
	"github.com/mattjoyce/fpv-workbench/internal/resolver"
)

func (s *server) queueAPI(w http.ResponseWriter, r *http.Request) error {
	switch r.URL.Path {
	case "/api/v2/queue/status":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			return problem(http.StatusMethodNotAllowed, "method not allowed")
		}
		return s.queueStatus(w, r)
	case "/api/v2/queue/clean":
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			return problem(http.StatusMethodNotAllowed, "method not allowed")
		}
		return s.queueClean(w, r)
	case "/api/v2/queue/hash":
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			return problem(http.StatusMethodNotAllowed, "method not allowed")
		}
		return s.queueHash(w, r)
	case "/api/v2/queue/events":
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			return problem(http.StatusMethodNotAllowed, "method not allowed")
		}
		return s.queueEvents(w, r)
	default:
		return problem(http.StatusNotFound, "not found")
	}
}

func (s *server) queueStatus(w http.ResponseWriter, r *http.Request) error {
	if s.ductile == nil || !s.ductile.Configured() {
		return sendJSON(w, r, http.StatusOK, map[string]any{
			"configured": false,
			"available":  false,
			"jobs":       []any{},
			"logs":       []any{},
		})
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	health, err := s.ductile.Health(ctx)
	if err != nil {
		return sendJSON(w, r, http.StatusOK, map[string]any{
			"configured": true,
			"available":  false,
			"error":      err.Error(),
			"jobs":       []any{},
			"logs":       []any{},
		})
	}
	jobsList, jerr := s.ductile.ListJobs(ctx, 50)
	logsList, lerr := s.ductile.ListJobLogs(ctx, 50)
	errMsg := ""
	if jerr != nil {
		errMsg = jerr.Error()
	} else if lerr != nil {
		errMsg = lerr.Error()
	}
	return sendJSON(w, r, http.StatusOK, map[string]any{
		"configured": true,
		"available":  jerr == nil && lerr == nil,
		"error":      errMsg,
		"health":     health,
		"jobs":       jobsList.Jobs,
		"logs":       logsList.Logs,
	})
}

type queueCleanRequest struct {
	Session  string   `json:"session"`
	Clip     string   `json:"clip,omitempty"`
	Profiles []string `json:"profiles"`
	Encoder  string   `json:"encoder,omitempty"`
}

func (s *server) queueClean(w http.ResponseWriter, r *http.Request) error {
	if s.ductile == nil || !s.ductile.Configured() {
		return problem(http.StatusServiceUnavailable, "Ductile queue is not configured")
	}
	var req queueCleanRequest
	if err := decodeJSONBody(r, &req); err != nil {
		return problem(http.StatusBadRequest, err.Error())
	}
	sess, clipID, profiles, err := s.validateQueueClean(req)
	if err != nil {
		return err
	}
	enqueued := make([]ductileclient.TriggerResponse, 0, len(profiles))
	for _, pid := range profiles {
		payload := map[string]any{"session": sess, "profile": pid}
		if clipID != "" {
			payload["clip"] = clipID
		}
		if req.Encoder != "" {
			payload["encoder"] = req.Encoder
		}
		tr, err := s.ductile.Trigger(r.Context(), "workbench", "clean", payload)
		if err != nil {
			if errors.Is(err, ductileclient.ErrUnavailable) {
				return problem(http.StatusServiceUnavailable, err.Error())
			}
			return err
		}
		enqueued = append(enqueued, tr)
	}
	return sendJSON(w, r, http.StatusAccepted, map[string]any{"enqueued": enqueued})
}

func (s *server) validateQueueClean(req queueCleanRequest) (sess, clipID string, profiles []string, err error) {
	sess = strings.TrimPrefix(strings.TrimSpace(req.Session), "session:")
	if sess == "" || strings.Contains(sess, "/") || !resolver.ValidEvidencePath(sess) {
		return "", "", nil, problem(http.StatusBadRequest, "valid session name is required")
	}
	clipID = strings.TrimSpace(req.Clip)
	if clipID != "" {
		hexID := strings.TrimPrefix(clipID, "rec:")
		if !recordingHex.MatchString(hexID) {
			return "", "", nil, problem(http.StatusBadRequest, "clip must be rec:<12 hex digits>")
		}
		clipID = "rec:" + hexID
	}
	if req.Encoder != "" && req.Encoder != "x264" && req.Encoder != "nvenc" {
		return "", "", nil, problem(http.StatusBadRequest, "encoder must be x264 or nvenc")
	}
	if len(req.Profiles) == 0 || len(req.Profiles) > 16 {
		return "", "", nil, problem(http.StatusBadRequest, "between 1 and 16 profile ids are required")
	}
	available, err := clean.LoadProfiles(s.cfg.ProfilesDir)
	if err != nil {
		return "", "", nil, err
	}
	known := make(map[string]bool, len(available))
	for _, p := range available {
		known[p.ID] = true
	}
	seen := make(map[string]bool, len(req.Profiles))
	for _, pid := range req.Profiles {
		pid = strings.TrimSpace(pid)
		if !known[pid] {
			return "", "", nil, problem(http.StatusBadRequest, fmt.Sprintf("unknown profile %q (save custom profile before queuing)", pid))
		}
		if !seen[pid] {
			seen[pid] = true
			profiles = append(profiles, pid)
		}
	}
	return sess, clipID, profiles, nil
}

type queueHashRequest struct {
	Session string `json:"session"`
	Verify  bool   `json:"verify"`
}

func (s *server) queueHash(w http.ResponseWriter, r *http.Request) error {
	if s.ductile == nil || !s.ductile.Configured() {
		return problem(http.StatusServiceUnavailable, "Ductile queue is not configured")
	}
	var req queueHashRequest
	if err := decodeJSONBody(r, &req); err != nil {
		return problem(http.StatusBadRequest, err.Error())
	}
	sess := strings.TrimPrefix(strings.TrimSpace(req.Session), "session:")
	if sess == "" || strings.Contains(sess, "/") || !resolver.ValidEvidencePath(sess) {
		return problem(http.StatusBadRequest, "valid session name is required")
	}
	tr, err := s.ductile.Trigger(r.Context(), "workbench", "hash", map[string]any{
		"session": sess,
		"verify":  req.Verify,
	})
	if err != nil {
		if errors.Is(err, ductileclient.ErrUnavailable) {
			return problem(http.StatusServiceUnavailable, err.Error())
		}
		return err
	}
	return sendJSON(w, r, http.StatusAccepted, map[string]any{"enqueued": tr})
}

func (s *server) queueEvents(w http.ResponseWriter, r *http.Request) error {
	if s.ductile == nil || !s.ductile.Configured() {
		return problem(http.StatusServiceUnavailable, "Ductile queue is not configured")
	}
	err := s.ductile.ProxyEvents(r.Context(), w, r.Header.Get("Last-Event-ID"))
	if err != nil && errors.Is(err, ductileclient.ErrUnavailable) {
		return problem(http.StatusServiceUnavailable, err.Error())
	}
	return err
}
