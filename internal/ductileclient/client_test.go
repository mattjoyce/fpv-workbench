package ductileclient

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestClientHealthTriggerListAndSSE(t *testing.T) {
	t.Parallel()
	const tok = "test-ductile-token-123"
	tokenFile := filepath.Join(t.TempDir(), "api.token")
	if err := os.WriteFile(tokenFile, []byte(tok+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			_ = json.NewEncoder(w).Encode(Healthz{Status: "ok", QueueDepth: 1, PluginsLoaded: 1, Version: "v1.1.0"})
		case "/plugin/workbench/clean":
			if r.Header.Get("Authorization") != "Bearer "+tok {
				http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
				return
			}
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(TriggerResponse{JobID: "job-1", Status: "queued", Plugin: "workbench", Command: "clean"})
		case "/jobs":
			_ = json.NewEncoder(w).Encode(JobListResponse{
				Jobs:  []JobItem{{JobID: "job-1", Plugin: "workbench", Command: "clean", Status: "running", CreatedAt: time.Now().UTC()}},
				Total: 1,
			})
		case "/job-logs":
			_ = json.NewEncoder(w).Encode(JobLogListResponse{
				Logs:  []JobLogItem{{JobID: "job-0", LogID: "log-0", Plugin: "workbench", Command: "hash", Status: "succeeded", CreatedAt: time.Now().UTC(), CompletedAt: time.Now().UTC()}},
				Total: 1,
			})
		case "/events":
			if r.Header.Get("Authorization") != "Bearer "+tok {
				http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "id: 1\nevent: job.completed\ndata: {\"job_id\":\"job-1\"}\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := New(srv.URL, tokenFile)
	ctx := context.Background()

	h, err := c.Health(ctx)
	if err != nil || h.Status != "ok" || h.QueueDepth != 1 {
		t.Fatalf("Health = (%+v, %v)", h, err)
	}
	tr, err := c.Trigger(ctx, "workbench", "clean", map[string]any{"session": "2026-12-12-peace-park", "profile": "natural"})
	if err != nil || tr.JobID != "job-1" {
		t.Fatalf("Trigger = (%+v, %v)", tr, err)
	}
	jl, err := c.ListJobs(ctx, 25)
	if err != nil || len(jl.Jobs) != 1 || jl.Jobs[0].JobID != "job-1" {
		t.Fatalf("ListJobs = (%+v, %v)", jl, err)
	}
	ll, err := c.ListJobLogs(ctx, 25)
	if err != nil || len(ll.Logs) != 1 || ll.Logs[0].JobID != "job-0" {
		t.Fatalf("ListJobLogs = (%+v, %v)", ll, err)
	}

	rec := httptest.NewRecorder()
	if err := c.ProxyEvents(ctx, rec, ""); err != nil {
		t.Fatalf("ProxyEvents: %v", err)
	}
	if !strings.Contains(rec.Body.String(), "event: job.completed") {
		t.Fatalf("unexpected SSE body: %q", rec.Body.String())
	}
}
