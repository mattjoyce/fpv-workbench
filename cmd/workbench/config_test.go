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
		_, _ = io.WriteString(w, "ready\n")
	}))
	defer srv.Close()
	data := filepath.Join(root, "data")
	if err := os.Mkdir(data, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FPV_WORKBENCH_DATA_ROOT", data)
	t.Setenv("FPV_WORKBENCH_LISTEN_ADDRESS", "localhost:8000")
	t.Setenv("FPV_WORKBENCH_TOKEN_FILE", token)
	t.Setenv("FPV_WORKBENCH_CONFIG", "missing.yaml")
	if err := os.Mkdir("cache", 0700); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, "config.yaml", fmt.Sprintf("anam_url: %s\ncache_dir: cache\nlisten_address: localhost:9000\n", srv.URL))
	args := []string{"--config", "config.yaml", "--listen-address", "localhost:8001"}
	report := checkJSON(t, true, args...)
	want := map[string][2]string{
		"data_root":             {data, "env:FPV_WORKBENCH_DATA_ROOT"},
		"anam_url":              {srv.URL, "config.yaml:1:"},
		"token_file":            {token, "env:FPV_WORKBENCH_TOKEN_FILE"},
		"cache_dir":             {filepath.Join(root, "cache"), "config.yaml:2:"},
		"job_timeout":           {"10m", "default:job_timeout"},
		"worker_restarts":       {"3", "default:worker_restarts"},
		"worker_restart_window": {"1m", "default:worker_restart_window"},
		"anam_refresh":          {"20s", "default:anam_refresh"},
		"listen_address":        {"localhost:8001", "explicit:--listen-address"},
		"blackbox_decode":       {"blackbox_decode", "default:blackbox_decode"},
		"ffmpeg":                {"ffmpeg", "default:ffmpeg"},
		"ffprobe":               {"ffprobe", "default:ffprobe"},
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
	base := fmt.Sprintf("data_root: %s\ncache_dir: %s\nanam_url: %s\nlisten_address: localhost:8800\n", path, filepath.Join(root, "afile", "cache"), srv.URL)
	writeFixture(t, filepath.Join(root, "afile"), "")
	writeFixture(t, path, base)
	r := checkJSON(t, false, "--config", path)
	if len(r.Settings) != len(config.Keys()) || r.Settings[2].Source != "default:token_file" {
		t.Fatalf("missing token default %+v", r.Settings)
	}
	if code := exitCode(run([]string{"config", "check", "--json", "--config", path}, io.Discard, io.Discard)); code != 3 {
		t.Errorf("failed dependencies exited %d, want 3", code)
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

func TestEnvBeatsFileWithoutFlag(t *testing.T) {
	clearMachineEnv(t)
	root := t.TempDir()
	t.Setenv("PATH", root)
	path := filepath.Join(root, "machine.yaml")
	writeFixture(t, path, fmt.Sprintf("data_root: %s\nanam_url: http://file:8807\ncache_dir: %s\nlisten_address: file:1\n", root, filepath.Join(root, "cache")))
	t.Setenv("FPV_WORKBENCH_LISTEN_ADDRESS", "env:2")
	for _, s := range checkJSON(t, false, "--config", path).Settings {
		if s.Key == "listen_address" && (s.Value != "env:2" || !strings.HasPrefix(s.Source, "env:")) {
			t.Fatalf("file beat env: %+v", s)
		}
	}
	for _, s := range checkJSON(t, false, "--config", path, "--listen-address", "flag:3").Settings {
		if s.Key == "listen_address" && s.Value != "flag:3" {
			t.Fatalf("env beat flag: %+v", s)
		}
	}
}

func TestPathsFollowTheConfigFileNotTheWorkingDirectory(t *testing.T) {
	clearMachineEnv(t)
	dir := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PATH", dir)
	t.Chdir(t.TempDir())
	path := filepath.Join(dir, "machine.yaml")
	writeFixture(t, path, "data_root: evidence\nanam_url: http://localhost:8807\ncache_dir: ~/.cache/fpv-workbench\ntoken_file: tokens/reader.token\nlisten_address: localhost:8800\n")
	got := map[string]string{}
	for _, s := range checkJSON(t, false, "--config", path).Settings {
		got[s.Key] = s.Value
	}
	want := map[string]string{
		"data_root":  filepath.Join(dir, "evidence"),
		"cache_dir":  filepath.Join(home, ".cache", "fpv-workbench"),
		"token_file": filepath.Join(dir, "tokens", "reader.token"),
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
	// A value from the environment or a flag is the shell's, so it follows the working directory.
	t.Setenv("FPV_WORKBENCH_DATA_ROOT", "shell-relative")
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range checkJSON(t, false, "--config", path).Settings {
		if s.Key == "data_root" && s.Value != filepath.Join(wd, "shell-relative") {
			t.Errorf("env path %q did not follow the working directory %q", s.Value, wd)
		}
	}
}

func TestCacheInsideDataRootRefused(t *testing.T) {
	clearMachineEnv(t)
	root := t.TempDir()
	t.Setenv("PATH", root)
	path := filepath.Join(root, "machine.yaml")
	for _, cache := range []string{root, filepath.Join(root, "cache"), "cache", "."} {
		writeFixture(t, path, fmt.Sprintf("data_root: %s\nanam_url: http://localhost:8807\ncache_dir: %s\nlisten_address: localhost:8800\n", root, cache))
		r := checkJSON(t, false, "--config", path)
		if r.Checks[0].OK || !strings.Contains(r.Checks[0].Detail, "inside data_root") {
			t.Errorf("cache %q accepted: %+v", cache, r.Checks[0])
		}
	}
}

func TestLoadFailureIsAnErrorObject(t *testing.T) {
	clearMachineEnv(t)
	t.Setenv("PATH", t.TempDir())
	var out bytes.Buffer
	err := run([]string{"config", "check", "--json", "--config", filepath.Join(t.TempDir(), "missing.yaml")}, &out, io.Discard)
	if code := exitCode(err); code != 2 {
		t.Fatalf("exit %d, %v", code, err)
	}
	var doc struct {
		Schema   string
		Version  string
		OK       bool
		Error    string
		Settings []any
	}
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Schema != "workbench.config.check/1" || doc.Version == "" || doc.OK || doc.Error == "" || doc.Settings == nil {
		t.Fatalf("%+v\n%s", doc, &out)
	}
	if strings.Contains(out.String(), `"settings":null`) {
		t.Fatal("settings is null")
	}
}

func TestToolPathsDefaultToPathAndCanBeSet(t *testing.T) {
	clearMachineEnv(t)
	dir := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PATH", t.TempDir()) // none of the tools is on PATH
	t.Chdir(t.TempDir())
	// A tool kept outside PATH, as blackbox_decode is on a machine that built it.
	tool := filepath.Join(home, "tools", "blackbox_decode")
	if err := os.MkdirAll(filepath.Dir(tool), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tool, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "machine.yaml")
	base := fmt.Sprintf("data_root: %s\nanam_url: http://localhost:8807\ncache_dir: %s\nlisten_address: localhost:8800\n", dir, t.TempDir())
	writeFixture(t, path, base)
	got := map[string][2]string{}
	r := checkJSON(t, false, "--config", path)
	for _, s := range r.Settings {
		got[s.Key] = [2]string{s.Value, s.Source}
	}
	for _, k := range []string{"blackbox_decode", "ffmpeg", "ffprobe"} {
		if got[k] != [2]string{k, "default:" + k} {
			t.Errorf("%s = %v, want the bare name from the default", k, got[k])
		}
	}
	for _, c := range r.Checks {
		if (c.Name == "blackbox_decode" || c.Name == "ffmpeg" || c.Name == "ffprobe") && c.OK {
			t.Errorf("%s found with an empty PATH", c.Name)
		}
	}

	// Set in the file with a home-relative path, and the check uses it.
	writeFixture(t, path, base+"blackbox_decode: ~/tools/blackbox_decode\nffmpeg: bin/ffmpeg\n")
	r = checkJSON(t, false, "--config", path)
	for _, s := range r.Settings {
		switch s.Key {
		case "blackbox_decode":
			if s.Value != tool || !strings.Contains(s.Source, "machine.yaml") {
				t.Errorf("blackbox_decode %+v", s)
			}
		case "ffmpeg":
			if s.Value != filepath.Join(dir, "bin", "ffmpeg") {
				t.Errorf("a relative tool path should follow the config file: %+v", s)
			}
		}
	}
	for _, c := range r.Checks {
		if c.Name == "blackbox_decode" && (!c.OK || c.Detail != tool) {
			t.Errorf("check ignored the configured path: %+v", c)
		}
		if c.Name == "ffmpeg" && c.OK {
			t.Errorf("a missing configured ffmpeg passed: %+v", c)
		}
	}

	// The environment and a flag override the file, like every other setting.
	t.Setenv("FPV_WORKBENCH_FFPROBE", tool)
	r = checkJSON(t, false, "--config", path, "--ffmpeg", tool)
	for _, c := range r.Checks {
		if (c.Name == "ffprobe" || c.Name == "ffmpeg") && !c.OK {
			t.Errorf("override not used: %+v", c)
		}
	}
}
