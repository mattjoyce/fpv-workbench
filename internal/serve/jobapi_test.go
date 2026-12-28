package serve

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/remote"
)

// TestJobAPIHelperProcess acts as a stand-in workbench binary for job API tests.
func TestJobAPIHelperProcess(t *testing.T) {
	if os.Getenv("WORKBENCH_JOB_HELPER") != "1" {
		return
	}
	// Strip test flags up to "--" if invoked with them, or inspect os.Args[1:].
	args := os.Args[1:]
	for i, a := range args {
		if a == "--" {
			args = args[i+1:]
			break
		}
	}
	if len(args) == 0 {
		os.Exit(2)
	}
	switch args[0] {
	case "version":
		_, _ = io.WriteString(os.Stdout, "workbench helper-1.0\n")
		os.Exit(0)
	case "doctor":
		_, _ = io.WriteString(os.Stderr, "checking dependencies...\n")
		_, _ = io.WriteString(os.Stdout, `{"schema":"workbench.doctor/1","ok":true}`+"\n")
		os.Exit(0)
	case "status":
		_, _ = io.WriteString(os.Stderr, "workbench: session missing\n")
		_, _ = io.WriteString(os.Stdout, `{"ok":false}`+"\n")
		os.Exit(1)
	case "extract":
		// Simulate a long-running job that streams progress until canceled.
		_, _ = io.WriteString(os.Stderr, "extract started\n")
		time.Sleep(30 * time.Second)
		os.Exit(0)
	default:
		os.Exit(2)
	}
}

// buildJobHelper builds a tiny helper shell script that invokes the test binary
// in helper mode with the exact argv passed by jobManager.
func buildJobHelper(t *testing.T) string {
	t.Helper()
	testBin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(t.TempDir(), "fake-workbench.sh")
	body := "#!/bin/sh\nexport WORKBENCH_JOB_HELPER=1\nexec \"" + testBin + "\" -test.run=^TestJobAPIHelperProcess$ -- \"$@\"\n"
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	return script
}

func writeTestToken(t *testing.T, tok string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "jobs.token")
	if err := os.WriteFile(p, []byte(tok+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func newTestJobServer(t *testing.T, tokenFile string) (*httptest.Server, *jobManager) {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	mgr := newJobManager(tokenFile, "/tmp/test-config.yaml", buildJobHelper(t), log)
	mgr.cancelGrace = 500 * time.Millisecond
	srv := &server{log: log, views: newHolder(), jobMgr: mgr}
	ts := httptest.NewServer(srv.handler())
	t.Cleanup(func() {
		ts.Close()
		mgr.Close()
	})
	return ts, mgr
}

func TestJobAPIAuthAndDisabledStates(t *testing.T) {
	t.Parallel()

	// 1. Disabled (empty token file) -> 503, while viewer routes remain open.
	tsDisabled, _ := newTestJobServer(t, "")
	resp, err := http.Get(tsDisabled.URL + "/api/v2/jobs")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("disabled GET /api/v2/jobs = %d, want 503", resp.StatusCode)
	}
	resp, err = http.Get(tsDisabled.URL + "/api/status")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("viewer GET /api/status = %d, want 200", resp.StatusCode)
	}

	// 2. Configured token -> missing or wrong token gets 401; viewer still 200.
	const secret = "server-secret-token-xyz"
	tokPath := writeTestToken(t, secret)
	ts, _ := newTestJobServer(t, tokPath)

	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v2/jobs", strings.NewReader(`{"command":"version"}`))
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("missing auth = %d, want 401", resp.StatusCode)
	}

	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/api/v2/jobs", strings.NewReader(`{"command":"version"}`))
	req.Header.Set("Authorization", "Bearer wrong-token")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong auth = %d, want 401", resp.StatusCode)
	}

	// Missing token file on disk -> 503.
	if err := os.Remove(tokPath); err != nil {
		t.Fatal(err)
	}
	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/api/v2/jobs", nil)
	req.Header.Set("Authorization", "Bearer "+secret)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("deleted token file = %d, want 503", resp.StatusCode)
	}
}

func TestJobAPIEndToEndWithClient(t *testing.T) {
	t.Parallel()
	const secret = "e2e-token-123456"
	tokPath := writeTestToken(t, secret)
	ts, _ := newTestJobServer(t, tokPath)

	client, err := remote.New(ts.URL, tokPath, remote.Options{
		PollInitial: 10 * time.Millisecond,
		PollMax:     25 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	// 1. Doctor returns JSON report + stderr log + exit 0.
	var stdout, stderr bytes.Buffer
	code, err := client.Run(context.Background(), remote.Request{Command: "doctor", Args: []string{"--json"}}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("Run doctor: %v", err)
	}
	if code != 0 {
		t.Fatalf("doctor exit code = %d, want 0", code)
	}
	if !strings.Contains(stdout.String(), `"workbench.doctor/1"`) {
		t.Errorf("doctor stdout = %q", stdout.String())
	}
	if !strings.Contains(stderr.String(), "checking dependencies") {
		t.Errorf("doctor stderr = %q", stderr.String())
	}

	// Verify GET /api/v2/jobs lists the finished job and GET /api/v2/jobs/{id} parsed Report.
	list, err := client.List(context.Background())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if list.Schema != remote.JobsListSchema || len(list.Jobs) != 1 {
		t.Fatalf("List = %+v", list)
	}
	gotJob, err := client.Get(context.Background(), list.Jobs[0].ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if gotJob.State != remote.StateSucceeded || len(gotJob.Report) == 0 {
		t.Errorf("Get job = %+v, want succeeded with parsed JSON report", gotJob)
	}

	// 2. Non-zero exit code (status -> exit 1) is preserved verbatim.
	stdout.Reset()
	stderr.Reset()
	code, err = client.Run(context.Background(), remote.Request{Command: "status", Session: "2026-12-12-peace-park", Args: []string{"--json"}}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("Run status: %v", err)
	}
	if code != 1 {
		t.Fatalf("status exit code = %d, want 1", code)
	}
	if strings.TrimSpace(stdout.String()) != `{"ok":false}` {
		t.Errorf("status stdout = %q", stdout.String())
	}
	if !strings.Contains(stderr.String(), "session missing") {
		t.Errorf("status stderr = %q", stderr.String())
	}
}

func TestJobAPICancelStopsRunningJob(t *testing.T) {
	t.Parallel()
	const secret = "cancel-secret-token"
	tokPath := writeTestToken(t, secret)
	ts, _ := newTestJobServer(t, tokPath)

	client, err := remote.New(ts.URL, tokPath, remote.Options{
		PollInitial: 10 * time.Millisecond,
		PollMax:     25 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	job, err := client.Start(context.Background(), remote.Request{Command: "extract", Session: "2026-12-12-peace-park"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if job.State != remote.StateRunning {
		t.Fatalf("state = %q, want running", job.State)
	}

	canceled, err := client.Cancel(context.Background(), job.ID)
	if err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if canceled.State != remote.StateCanceled {
		t.Fatalf("canceled state = %q, want canceled", canceled.State)
	}
}

func TestJobAPIRejectsDisallowedRequestsAndEnforcesConcurrency(t *testing.T) {
	t.Parallel()
	const secret = "cap-secret-token"
	tokPath := writeTestToken(t, secret)
	ts, mgr := newTestJobServer(t, tokPath)
	mgr.maxConcurrent = 1

	// Disallowed command directly over HTTP -> 400.
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v2/jobs", strings.NewReader(`{"command":"serve"}`))
	req.Header.Set("Authorization", "Bearer "+secret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("disallowed command status = %d, want 400", resp.StatusCode)
	}

	// Unknown JSON field -> 400.
	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/api/v2/jobs", strings.NewReader(`{"command":"version","extra":1}`))
	req.Header.Set("Authorization", "Bearer "+secret)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown field status = %d, want 400", resp.StatusCode)
	}

	// Concurrency cap -> second concurrent job gets 429.
	client, err := remote.New(ts.URL, tokPath, remote.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	first, err := client.Start(context.Background(), remote.Request{Command: "extract", Session: "2026-12-12"})
	if err != nil {
		t.Fatalf("first Start: %v", err)
	}
	defer func() { _, _ = client.Cancel(context.Background(), first.ID) }()

	if _, err := client.Start(context.Background(), remote.Request{Command: "version"}); err == nil {
		t.Fatal("second concurrent job succeeded, want 429")
	} else if !strings.Contains(err.Error(), "429") {
		t.Fatalf("second job err = %v, want 429", err)
	}
}

func TestJobAPIMethodNotAllowedAndNotFound(t *testing.T) {
	t.Parallel()
	const secret = "method-secret-token"
	tokPath := writeTestToken(t, secret)
	ts, _ := newTestJobServer(t, tokPath)

	req, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/v2/jobs", nil)
	req.Header.Set("Authorization", "Bearer "+secret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("DELETE /api/v2/jobs = %d, want 405", resp.StatusCode)
	}

	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/api/v2/jobs/job_missing1234", nil)
	req.Header.Set("Authorization", "Bearer "+secret)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]string
	_ = json.NewDecoder(resp.Body).Decode(&body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET missing job = %d, want 404", resp.StatusCode)
	}
}
