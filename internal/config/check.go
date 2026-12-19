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

	"github.com/mattjoyce/fpv-workbench/internal/jobs"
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
	return Within(what, deadline, fn)
}

// Within runs fn and waits for it at most d. A call that is still running then
// is abandoned: its goroutine stays blocked in the syscall until the mount
// answers or the process exits, and its result is dropped. The error names what
// did not answer and matches ErrNotAnswering.
func Within[T any](what string, d time.Duration, fn func() (T, error)) (T, error) {
	return WithinContext(context.Background(), what, d, fn)
}

// WithinContext is Within that also stops waiting when ctx ends. A call that is
// still running then is abandoned in the same way, and the error wraps the
// context's, so errors.Is(err, context.Canceled) says an interrupt and not a
// mount that did not answer.
func WithinContext[T any](ctx context.Context, what string, d time.Duration, fn func() (T, error)) (T, error) {
	type outcome struct {
		v   T
		err error
	}
	done := make(chan outcome, 1) // buffered, so an abandoned call can still send and exit
	go func() { v, err := fn(); done <- outcome{v, err} }()
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case o := <-done:
		return o.v, o.err
	case <-ctx.Done():
		var zero T
		return zero, fmt.Errorf("%s: %w", what, context.Cause(ctx))
	case <-timer.C:
		var zero T
		return zero, fmt.Errorf("%s %w after %s", what, ErrNotAnswering, d)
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
	tools := c.Dependencies()
	var unproven *UnprovenCacheError
	if errors.As(err, &unproven) {
		r.Settings, tools = unproven.Settings, unproven.Dependencies
	}
	if r.Settings == nil {
		r.Settings = []Setting{}
	}
	if err != nil {
		r.Error = err.Error()
		r.code = 2
		if errors.Is(err, ErrNotAnswering) || errors.Is(err, ErrCacheUnproven) {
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
	for _, tool := range []struct{ name, path string }{{"ffmpeg", tools.FFmpeg}, {"ffprobe", tools.FFprobe}, {"blackbox_decode", tools.BlackboxDecode}} {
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
			dir, err := openRoot(c.DataRoot)
			if err == nil {
				err = dir.Close()
			}
			return struct{}{}, err
		})
		return result(key, "reachable", err)
	case "cache_dir":
		_, err := bounded("cache", func() (struct{}, error) { return struct{}{}, CheckCache(c.CacheDir) })
		return result(key, "writable", err)
	case "token_file":
		name := filepath.Base(c.TokenFile)
		problem, err := bounded("token file", func() (string, error) { return CheckToken(c.TokenFile), nil })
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

// CheckToken reports a problem with the token file without reading it, or ""
// when there is none. Opening proves the process may read it, and the file is
// closed unread. The answer never holds the token.
func CheckToken(path string) string {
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

// CheckCache makes the cache directory if it is missing, as the job store does,
// refuses one on a remote filesystem, and proves a file can be written there. It
// is not bounded: the caller runs it with Within.
func CheckCache(path string) error { return checkCache(path, jobs.CheckLocal) }

// checkCache makes the cache directory if it is missing, as the job store does,
// and proves a file can be written there. Config.Load has already refused a
// directory that resolves into the data root. The local-disk rule runs first,
// on the nearest existing directory, so a cache on the NAS is refused before a
// folder or a probe file is written there.
func checkCache(path string, local func(string) error) error {
	if err := local(path); err != nil {
		return err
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
