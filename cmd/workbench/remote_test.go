package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/remote"
)

func TestRemoteCLIRoundTripAndExitCodes(t *testing.T) {
	t.Parallel()
	const secret = "cli-remote-secret"
	tokPath := filepath.Join(t.TempDir(), "jobs.token")
	if err := os.WriteFile(tokPath, []byte(secret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	exit0, exit1 := 0, 1
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/api/v2/jobs" {
			var req remote.Request
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusAccepted)
			if req.Command == "version" {
				_ = json.NewEncoder(w).Encode(remote.Job{
					Schema:   remote.JobSchema,
					ID:       "job_version01",
					Command:  "version",
					State:    remote.StateSucceeded,
					ExitCode: &exit0,
					Stdout:   "workbench v9.9.9\n",
				})
				return
			}
			_ = json.NewEncoder(w).Encode(remote.Job{
				Schema:   remote.JobSchema,
				ID:       "job_status01",
				Command:  req.Command,
				Session:  req.Session,
				State:    remote.StateFailed,
				ExitCode: &exit1,
				Log:      "workbench: failed\n",
				Stdout:   "{\"ok\":false}\n",
			})
		}
	}))
	defer srv.Close()

	// 1. Succeeding remote command prints exact stdout and exits 0.
	var out, errOut bytes.Buffer
	err := runContext(context.Background(), []string{"--remote", srv.URL, "--remote-token-file", tokPath, "version"}, &out, &errOut)
	if err != nil {
		t.Fatalf("remote version err: %v", err)
	}
	if out.String() != "workbench v9.9.9\n" {
		t.Errorf("stdout = %q", out.String())
	}

	// 2. Failing remote command preserves exit code 1 and marks silent so stderr is not duplicated.
	out.Reset()
	errOut.Reset()
	err = runContext(context.Background(), []string{"--remote=" + srv.URL, "--remote-token-file=" + tokPath, "status", "2026-12-12", "--json"}, &out, &errOut)
	if got := exitCode(err); got != 1 {
		t.Fatalf("remote status exitCode = %d (err=%v), want 1", got, err)
	}
	if !isSilentExit(err) {
		t.Errorf("expected silent exitError for remote non-zero exit")
	}
	if out.String() != "{\"ok\":false}\n" {
		t.Errorf("stdout = %q", out.String())
	}
	if errOut.String() != "workbench: failed\n" {
		t.Errorf("stderr = %q", errOut.String())
	}

	// 3. Disallowed command fails locally with exit 2.
	err = runContext(context.Background(), []string{"--remote", srv.URL, "--remote-token-file", tokPath, "serve"}, &out, &errOut)
	if got := exitCode(err); got != exitUsage {
		t.Fatalf("remote serve exitCode = %d (err=%v), want 2", got, err)
	}

	// 4. Auth failure exits 3 (dependency error) and is NOT silent.
	wrongTok := filepath.Join(t.TempDir(), "wrong.token")
	if err := os.WriteFile(wrongTok, []byte("wrong\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	err = runContext(context.Background(), []string{"--remote", srv.URL, "--remote-token-file", wrongTok, "version"}, &out, &errOut)
	if got := exitCode(err); got != exitDependency {
		t.Fatalf("remote wrong token exitCode = %d (err=%v), want 3", got, err)
	}
	if isSilentExit(err) {
		t.Errorf("auth error should not be silent")
	}

	// 5. --remote-token-file without --remote fails with exit 2.
	err = runContext(context.Background(), []string{"--remote-token-file", tokPath, "version"}, &out, &errOut)
	if got := exitCode(err); got != exitUsage || !strings.Contains(err.Error(), "requires --remote") {
		t.Fatalf("orphan token flag = (%d, %v), want exit 2", got, err)
	}
}
