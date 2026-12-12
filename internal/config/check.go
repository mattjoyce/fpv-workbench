package config

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// ReportSchema names the config check report in the CLI contract.
const ReportSchema = "workbench.config.check/1"

// ErrNotAnswering means a filesystem call did not return before its deadline.
var ErrNotAnswering = errors.New("not answering")

// deadline bounds every filesystem call and the Anam probe. A hung mount blocks
// a syscall that no context reaches, so the call runs in a goroutine that is
// abandoned when the deadline passes.
var deadline = 3 * time.Second

func bounded[T any](what string, fn func() (T, error)) (T, error) {
	type outcome struct {
		v   T
		err error
	}
	done := make(chan outcome, 1)
	go func() { v, err := fn(); done <- outcome{v, err} }()
	timer := time.NewTimer(deadline)
	defer timer.Stop()
	select {
	case o := <-done:
		return o.v, o.err
	case <-timer.C:
		var zero T
		return zero, fmt.Errorf("%s %w after %s", what, ErrNotAnswering, deadline)
	}
}

// Item is the outcome of one check.
type Item struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

// Report is the config check result. Error is set when the config did not load.
type Report struct {
	Schema   string    `json:"schema"`
	Version  string    `json:"version"`
	OK       bool      `json:"ok"`
	Error    string    `json:"error,omitempty"`
	Settings []Setting `json:"settings"`
	Checks   []Item    `json:"checks"`

	code int
}

// ExitCode follows the CLI contract: 0 when every check passed, 2 when the
// config did not load, and 3 when a dependency is missing or not answering.
func (r Report) ExitCode() int { return r.code }

func result(name, success string, err error) Item {
	if err != nil {
		return Item{name, false, err.Error()}
	}
	return Item{name, true, success}
}

// Check loads the config and probes every dependency. It always returns a report.
func Check(path string, flags map[string]string, version string) Report {
	c, err := Load(path, flags)
	r := Report{Schema: ReportSchema, Version: version, Settings: c.Settings(), Checks: []Item{result("config", path, err)}}
	if r.Settings == nil {
		r.Settings = []Setting{}
	}
	if err != nil {
		r.Error = err.Error()
		r.code = 2
		if errors.Is(err, ErrNotAnswering) {
			r.code = 3
		}
	}
	for _, key := range []string{"data_root", "cache_dir", "token_file", "anam_url"} {
		if err != nil {
			r.Checks = append(r.Checks, Item{key, false, "config unavailable"})
			continue
		}
		r.Checks = append(r.Checks, probe(key, c))
	}
	for _, tool := range []struct{ name, path string }{{"ffmpeg", c.FFmpeg}, {"ffprobe", c.FFprobe}, {"blackbox_decode", c.BlackboxDecode}} {
		if tool.path == "" { // the config did not load: look for the default name
			tool.path = tool.name
		}
		found, err := bounded(tool.name, func() (string, error) { return exec.LookPath(tool.path) })
		r.Checks = append(r.Checks, result(tool.name, found, err))
	}
	r.OK = true
	for _, c := range r.Checks {
		if !c.OK {
			r.OK = false
			if r.code == 0 {
				r.code = 3
			}
		}
	}
	return r
}

func probe(key string, c Config) Item {
	switch key {
	case "data_root":
		_, err := bounded("data root", func() (struct{}, error) {
			dir, err := os.OpenRoot(c.DataRoot)
			if err == nil {
				err = dir.Close()
			}
			return struct{}{}, err
		})
		return result(key, "reachable", err)
	case "cache_dir":
		_, err := bounded("cache", func() (struct{}, error) { return struct{}{}, checkCache(c.CacheDir, c.DataRoot) })
		return result(key, "writable", err)
	case "token_file":
		name := filepath.Base(c.TokenFile)
		problem, err := bounded("token file", func() (string, error) { return checkToken(c.TokenFile), nil })
		switch {
		case err != nil:
			return Item{key, false, name + " " + err.Error()}
		case problem != "":
			return Item{key, false, name + " " + problem}
		}
		return Item{key, true, name + " present"}
	default:
		return result(key, "answering", health(c.AnamURL))
	}
}

// checkToken reports a problem with the token file without reading it. Opening
// proves the process may read it, and the file is closed unread.
func checkToken(path string) string {
	info, err := os.Stat(path)
	switch {
	case err != nil:
		return "missing or unavailable"
	case !info.Mode().IsRegular():
		return "is not a regular file"
	case info.Size() == 0:
		return "is empty"
	}
	f, err := os.Open(path) //nolint:gosec // The machine config names the token file; it is closed unread.
	if err != nil {
		return "is not readable"
	}
	if f.Close() != nil {
		return "is not readable"
	}
	return ""
}

// checkCache makes the cache directory if it is missing, as the job store does,
// and proves a file can be written there. It refuses a directory that resolves
// into the data root, before creating anything.
func checkCache(path, dataRoot string) error {
	if root, err := filepath.EvalSymlinks(dataRoot); err == nil {
		if real, ok := resolveExisting(path); ok && within(root, real) {
			return fmt.Errorf("cache %s resolves inside the data root %s", real, root)
		}
	}
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(path, ".workbench-check-*")
	if err != nil {
		return err
	}
	_, writeErr := f.Write([]byte{0})
	return errors.Join(writeErr, f.Close(), os.Remove(f.Name()))
}

// resolveExisting resolves symlinks in the longest existing prefix of path and
// appends the rest, so a cache that does not exist yet can still be placed.
func resolveExisting(path string) (string, bool) {
	rest := ""
	for dir := path; ; dir = filepath.Dir(dir) {
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(real, rest), true
		}
		if filepath.Dir(dir) == dir {
			return "", false
		}
		rest = filepath.Join(filepath.Base(dir), rest)
	}
}

// healthBody is what Anam's /healthz answers when its ledger is readable.
const healthBody = "ready"

// health asks Anam's /healthz. It ignores HTTP_PROXY, since the daemon is on
// the tailnet or the loopback, and does not follow redirects.
func health(base string) error {
	ctx, cancel := context.WithTimeout(context.Background(), deadline)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(base, "/")+"/healthz", http.NoBody)
	if err != nil {
		return errors.New("invalid Anam URL")
	}
	client := http.Client{
		Transport:     &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: deadline}).DialContext},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("anam %w after %s", ErrNotAnswering, deadline)
		}
		return err
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 64))
	if err := errors.Join(readErr, resp.Body.Close()); err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("health check returned HTTP %d", resp.StatusCode)
	}
	if strings.TrimSpace(string(body)) != healthBody {
		return errors.New("health check answered something other than the Anam ready response")
	}
	return nil
}

// Write prints the report as one JSON document or as text.
func (r Report) Write(out io.Writer, asJSON bool) error {
	if asJSON {
		return json.NewEncoder(out).Encode(r)
	}
	for _, s := range r.Settings {
		if _, err := fmt.Fprintf(out, "%s = %s (%s)\n", s.Key, s.Value, s.Source); err != nil {
			return err
		}
	}
	for _, c := range r.Checks {
		status := "PASS"
		if !c.OK {
			status = "FAIL"
		}
		if _, err := fmt.Fprintf(out, "%s %s  %s\n", status, c.Name, c.Detail); err != nil {
			return err
		}
	}
	return nil
}
