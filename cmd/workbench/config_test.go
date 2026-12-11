package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/config"
)

func writeFixture(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
}

type checkReport struct {
	Settings []struct{ Key, Value, Source string }
	Checks   []struct {
		Name, Detail string
		OK           bool
	}
}

func checkJSON(t *testing.T, wantOK bool, args ...string) checkReport {
	t.Helper()
	var out bytes.Buffer
	err := run(append([]string{"config", "check", "--json"}, args...), &out, io.Discard)
	if (err == nil) != wantOK {
		t.Fatalf("check returned %v\n%s", err, &out)
	}
	if strings.Contains(out.String(), "private-test-content") {
		t.Fatal("report contained token contents")
	}
	var r checkReport
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	if len(r.Checks) != 8 {
		t.Fatalf("got %d checks", len(r.Checks))
	}
	return r
}

// Isolate the probes from settings inherited from the developer's machine.
func clearMachineEnv(t *testing.T) {
	t.Helper()
	for _, k := range config.Keys() {
		name := "FPV_WORKBENCH_" + strings.ToUpper(k)
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
}

func TestConfigLayersAndChecks(t *testing.T) {
	clearMachineEnv(t)
	root := t.TempDir()
	t.Chdir(root)
	for _, tool := range []string{"ffmpeg", "ffprobe", "blackbox_decode"} {
		if runtime.GOOS == "windows" {
			tool += ".exe"
		}
		writeFixture(t, filepath.Join(root, tool), "")
	}
	t.Setenv("PATH", root)
	token := filepath.Join(root, "reader.token")
	writeFixture(t, token, "private-test-content")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/healthz" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected health request")
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	t.Setenv("FPV_WORKBENCH_DATA_ROOT", root)
	t.Setenv("FPV_WORKBENCH_LISTEN_ADDRESS", "localhost:8000")
	t.Setenv("FPV_WORKBENCH_TOKEN_FILE", token)
	t.Setenv("FPV_WORKBENCH_CONFIG", "missing.yaml")
	writeFixture(t, "config.yaml", fmt.Sprintf("anam_url: %s\ncache_dir: .\nlisten_address: localhost:9000\n", srv.URL))
	args := []string{"--config", "config.yaml", "--listen-address", "localhost:8001"}
	report := checkJSON(t, true, args...)
	want := map[string][2]string{
		"data_root":             {root, "env:FPV_WORKBENCH_DATA_ROOT"},
		"anam_url":              {srv.URL, "config.yaml:1:"},
		"token_file":            {token, "env:FPV_WORKBENCH_TOKEN_FILE"},
		"cache_dir":             {root, "config.yaml:2:"},
		"job_timeout":           {"10m", "default:job_timeout"},
		"worker_restarts":       {"3", "default:worker_restarts"},
		"worker_restart_window": {"1m", "default:worker_restart_window"},
		"listen_address":        {"localhost:8001", "explicit:--listen-address"},
	}
	for _, s := range report.Settings {
		expected := want[s.Key]
		if s.Value != expected[0] || !strings.Contains(s.Source, expected[1]) {
			t.Errorf("unexpected setting %+v", s)
		}
		delete(want, s.Key)
	}
	if len(want) != 0 {
		t.Errorf("missing settings %v", want)
	}
	var human bytes.Buffer
	if err := run(append([]string{"config", "check"}, args...), &human, io.Discard); err != nil || !strings.Contains(human.String(), "reader.token present") || strings.Contains(human.String(), "private-test-content") {
		t.Fatalf("human report failed: %v", err)
	}
	checkJSON(t, false)
	t.Setenv("FPV_WORKBENCH_CONFIG", "config.yaml")
	checkJSON(t, true)
	t.Setenv("FPV_WORKBENCH_CONFIG", "")
	checkJSON(t, true)
}

func TestConfigFailureReport(t *testing.T) {
	clearMachineEnv(t)
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	t.Setenv("PATH", root)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }))
	defer srv.Close()
	path := filepath.Join(root, "machine.yaml")
	base := fmt.Sprintf("data_root: %s\ncache_dir: %s\nanam_url: %s\nlisten_address: localhost:8800\n", path, path, srv.URL)
	writeFixture(t, path, base)
	r := checkJSON(t, false, "--config", path)
	if len(r.Settings) != len(config.Keys()) || r.Settings[2].Source != "default:token_file" {
		t.Fatalf("missing token default %+v", r.Settings)
	}
	for _, c := range r.Checks {
		if c.OK != (c.Name == "config") {
			t.Errorf("unexpected result %+v", c)
		}
	}
	for _, body := range []string{base + "typo: wrong\n", base + "token: private-test-content\n", strings.Replace(base, "localhost:8800", "[]", 1), base + "cache_dir: b\n", base + "---\n{}"} {
		writeFixture(t, path, body)
		r := checkJSON(t, false, "--config", path)
		if r.Checks[0].OK || r.Checks[1].Detail != "config unavailable" {
			t.Fatal("invalid config accepted")
		}
	}
}

func TestAnamCredentialNeverPrinted(t *testing.T) {
	clearMachineEnv(t)
	root := t.TempDir()
	t.Setenv("PATH", root)
	base := fmt.Sprintf("data_root: %s\ncache_dir: %s\nlisten_address: localhost:8800\n", root, root)
	path := filepath.Join(root, "machine.yaml")
	for _, bad := range []string{"http://user:SECRETTOKEN@host:8807", "http://host:8807?token=SECRETTOKEN", "http://SECRETTOKEN@host:8807/"} {
		for _, source := range []string{"file", "env", "flag"} {
			t.Run(source+" "+bad, func(t *testing.T) {
				args := []string{"--config", path}
				body := base + "anam_url: http://ok:8807\n"
				switch source {
				case "file":
					body = base + "anam_url: " + bad + "\n"
				case "env":
					t.Setenv("FPV_WORKBENCH_ANAM_URL", bad)
				case "flag":
					args = append(args, "--anam-url", bad)
				}
				writeFixture(t, path, body)
				for _, mode := range [][]string{{"config", "check"}, {"config", "check", "--json"}} {
					var out, errOut bytes.Buffer
					err := run(append(mode, args...), &out, &errOut)
					if err == nil {
						t.Fatal("credential in anam_url accepted")
					}
					all := out.String() + errOut.String() + err.Error()
					if strings.Contains(all, "SECRETTOKEN") {
						t.Fatalf("secret printed by %v:\n%s", mode, all)
					}
				}
			})
		}
	}
}
