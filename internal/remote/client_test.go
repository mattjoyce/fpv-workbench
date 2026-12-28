package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func writeTokenFile(t *testing.T, tok string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "jobs.token")
	if err := os.WriteFile(p, []byte(tok+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestClientRunStreamsLogAndReturnsExitCode(t *testing.T) {
	t.Parallel()
	const secret = "test-secret-token-123456"
	tokenPath := writeTokenFile(t, secret)

	var mu sync.Mutex
	polls := 0
	exit1 := 1
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secret {
			http.Error(w, "nope", http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v2/jobs":
			var req Request
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode request: %v", err)
			}
			if req.Command != "extract" || req.Session != "2026-12-12" {
				t.Errorf("unexpected req: %+v", req)
			}
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(Job{
				Schema:  JobSchema,
				ID:      "job_12345678",
				Command: req.Command,
				Session: req.Session,
				State:   StateRunning,
				Log:     "step 1\n",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/jobs/job_12345678":
			mu.Lock()
			polls++
			n := polls
			mu.Unlock()
			if n == 1 {
				_ = json.NewEncoder(w).Encode(Job{
					Schema:  JobSchema,
					ID:      "job_12345678",
					Command: "extract",
					Session: "2026-12-12",
					State:   StateRunning,
					Log:     "step 1\nstep 2\n",
				})
				return
			}
			_ = json.NewEncoder(w).Encode(Job{
				Schema:   JobSchema,
				ID:       "job_12345678",
				Command:  "extract",
				Session:  "2026-12-12",
				State:    StateFailed,
				ExitCode: &exit1,
				Log:      "step 1\nstep 2\ndone\n",
				Stdout:   "{\"ok\":false}\n",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c, err := New(srv.URL, tokenPath, Options{PollInitial: 5 * time.Millisecond, PollMax: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	var stdout, stderr bytes.Buffer
	code, err := c.Run(context.Background(), Request{Command: "extract", Session: "2026-12-12"}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("Run error: %v", err)
	}
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if stdout.String() != "{\"ok\":false}\n" {
		t.Errorf("stdout = %q", stdout.String())
	}
	if stderr.String() != "step 1\nstep 2\ndone\n" {
		t.Errorf("stderr = %q, want incremental log without duplication", stderr.String())
	}
}

func TestClientRunCancelsRemoteJobOnContextCancel(t *testing.T) {
	t.Parallel()
	tokenPath := writeTokenFile(t, "cancel-token-value")
	canceled := make(chan struct{}, 1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v2/jobs":
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(Job{Schema: JobSchema, ID: "job_cancel01", Command: "doctor", State: StateRunning})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/jobs/job_cancel01":
			_ = json.NewEncoder(w).Encode(Job{Schema: JobSchema, ID: "job_cancel01", Command: "doctor", State: StateRunning})
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v2/jobs/job_cancel01":
			select {
			case canceled <- struct{}{}:
			default:
			}
			_ = json.NewEncoder(w).Encode(Job{Schema: JobSchema, ID: "job_cancel01", Command: "doctor", State: StateCanceled})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c, err := New(srv.URL, tokenPath, Options{PollInitial: 5 * time.Millisecond, PollMax: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, err = c.Run(ctx, Request{Command: "doctor"}, nil, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Run err = %v, want context.DeadlineExceeded", err)
	}
	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("expected DELETE /api/v2/jobs/job_cancel01 on context cancellation")
	}
}

func TestClientNeverLeaksTokenAndRefusesRedirects(t *testing.T) {
	t.Parallel()
	const secret = "super-secret-bearer-token-999"
	tokenPath := writeTokenFile(t, secret)

	// Echo the Authorization header in error body and Location to confirm redaction.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/jobs" {
			if r.Method == http.MethodPost {
				w.Header().Set("Location", "http://evil.example/?tok="+secret)
				w.WriteHeader(http.StatusFound)
				_, _ = w.Write([]byte("echoed " + secret))
				return
			}
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("rejected " + secret))
		}
	}))
	defer srv.Close()

	c, err := New(srv.URL, tokenPath, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	if _, err := c.Start(context.Background(), Request{Command: "version"}); !errors.Is(err, ErrUnexpected) {
		t.Fatalf("redirect err = %v, want ErrUnexpected", err)
	} else if strings.Contains(err.Error(), secret) {
		t.Fatalf("redirect error leaked token: %v", err)
	}

	if _, err := c.List(context.Background()); !errors.Is(err, ErrTokenRefused) {
		t.Fatalf("401 err = %v, want ErrTokenRefused", err)
	} else if strings.Contains(err.Error(), secret) {
		t.Fatalf("401 error leaked token: %v", err)
	}
}

func TestClientStatusClassifications(t *testing.T) {
	t.Parallel()
	tokenPath := writeTokenFile(t, "tok-status")

	for _, tc := range []struct {
		code int
		want error
	}{
		{http.StatusBadRequest, ErrInvalidRequest},
		{http.StatusUnauthorized, ErrTokenRefused},
		{http.StatusTooManyRequests, ErrTooManyJobs},
		{http.StatusServiceUnavailable, ErrUnavailable},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(tc.code)
		}))
		c, err := New(srv.URL, tokenPath, Options{})
		if err != nil {
			srv.Close()
			t.Fatal(err)
		}
		_, err = c.Start(context.Background(), Request{Command: "version"})
		c.Close()
		srv.Close()
		if !errors.Is(err, tc.want) {
			t.Errorf("HTTP %d: err = %v, want %v", tc.code, err, tc.want)
		}
	}
}
