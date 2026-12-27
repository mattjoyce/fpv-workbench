package config

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// shortDeadline makes a hung call fail fast. It changes package state, so the
// tests that use it are not parallel.
func shortDeadline(t *testing.T) {
	t.Helper()
	old := deadline
	deadline = 300 * time.Millisecond
	t.Cleanup(func() { deadline = old })
}

func anam(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestHealthShape(t *testing.T) {
	shortDeadline(t)
	ready := anam(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ready\n") })
	if err := health(ready); err != nil {
		t.Fatal(err)
	}
	for name, h := range map[string]http.HandlerFunc{
		"any 200":   func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "<html>router login</html>") },
		"empty 200": func(http.ResponseWriter, *http.Request) {},
		"unavailable": func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "not ready", http.StatusServiceUnavailable)
		},
		"not ready 200": func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "not ready") },
	} {
		if err := health(anam(t, h)); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestHealthRefusedAndTimeout(t *testing.T) {
	shortDeadline(t)
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	if err := health(url); err == nil || errors.Is(err, ErrNotAnswering) {
		t.Fatalf("closed port should be refused, got %v", err)
	}
	release := make(chan struct{})
	slow := anam(t, func(http.ResponseWriter, *http.Request) { <-release })
	t.Cleanup(func() { close(release) })
	start := time.Now()
	err := health(slow)
	if !errors.Is(err, ErrNotAnswering) || time.Since(start) > 2*time.Second {
		t.Fatalf("slow Anam: %v after %s", err, time.Since(start))
	}
}

func TestHealthDoesNotFollowRedirects(t *testing.T) {
	shortDeadline(t)
	var hits atomic.Int32
	target := anam(t, func(w http.ResponseWriter, _ *http.Request) { hits.Add(1); _, _ = io.WriteString(w, "ready") })
	redirect := anam(t, func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target, http.StatusFound) })
	err := health(redirect)
	if err == nil || !strings.Contains(err.Error(), "302") || hits.Load() != 0 {
		t.Fatalf("redirect followed: %v, target hit %d times", err, hits.Load())
	}
}

func TestHealthIgnoresProxyEnvironment(t *testing.T) {
	shortDeadline(t)
	var hits atomic.Int32
	proxy := anam(t, func(w http.ResponseWriter, _ *http.Request) { hits.Add(1); _, _ = io.WriteString(w, "ready") })
	for _, name := range []string{"HTTP_PROXY", "http_proxy", "ALL_PROXY"} {
		t.Setenv(name, proxy)
	}
	t.Setenv("NO_PROXY", "")
	if err := health("http://anam.invalid:8807"); err == nil || hits.Load() != 0 {
		t.Fatalf("request went through the proxy: %v, %d hits", err, hits.Load())
	}
}

func TestTokenProblems(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string, mode os.FileMode) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if err := os.Mkdir(filepath.Join(dir, "adir"), 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	good := write("good", "private-test-content", 0600)
	if err := os.Symlink(good, link); err != nil {
		t.Fatal(err)
	}
	unreadable := write("nomode", "private-test-content", 0)
	for _, tc := range []struct {
		path string
		want string
	}{
		{good, ""},
		{link, ""},
		{write("empty", "", 0600), "is empty"},
		{filepath.Join(dir, "adir"), "is not a regular file"},
		{filepath.Join(dir, "missing"), "missing or unavailable"},
	} {
		if got := CheckToken(tc.path); got != tc.want {
			t.Errorf("%s: %q, want %q", filepath.Base(tc.path), got, tc.want)
		}
	}
	if f, err := os.Open(unreadable); err == nil { // running as root
		_ = f.Close()
		t.Log("mode 000 is readable for this user; skipping that case")
	} else if got := CheckToken(unreadable); got != "is not readable" {
		t.Errorf("mode 000: %q", got)
	}
}

func TestBoundedGivesUp(t *testing.T) {
	shortDeadline(t)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	start := time.Now()
	_, err := bounded("data root", func() (int, error) { <-release; return 1, nil })
	if !errors.Is(err, ErrNotAnswering) || !strings.Contains(err.Error(), "data root") || time.Since(start) > 2*time.Second {
		t.Fatalf("%v after %s", err, time.Since(start))
	}
	if v, err := bounded("fast", func() (int, error) { return 7, nil }); v != 7 || err != nil {
		t.Fatal(v, err)
	}
}

func TestCacheIsCreated(t *testing.T) {
	t.Parallel()
	fresh := filepath.Join(t.TempDir(), "a", "b", "cache")
	if err := checkCache(fresh, func(string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	left, err := os.ReadDir(fresh)
	if err != nil || len(left) != 0 {
		t.Fatalf("the probe file stayed behind: %v %v", left, err)
	}
}

// The cache is compared with the data root by file identity, so a spelling the
// strings do not match still counts: a symlink, a symlink to a place below it,
// and a case difference on a case-insensitive disk.
func TestCacheNeverResolvesIntoTheDataRoot(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	if err := os.MkdirAll(filepath.Join(data, "flights"), 0700); err != nil {
		t.Fatal(err)
	}
	toData := filepath.Join(dir, "to-data")
	toFlights := filepath.Join(dir, "to-flights")
	for link, target := range map[string]string{toData: data, toFlights: filepath.Join(data, "flights")} {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	bad := []string{data, filepath.Join(data, "new"), toData, filepath.Join(toData, "new", "deeper"), toFlights, filepath.Join(toFlights, "cache")}
	if info, err := os.Stat(filepath.Join(dir, "DATA")); err == nil && os.SameFile(info, mustStat(t, data)) {
		bad = append(bad, filepath.Join(dir, "DATA", "cachecase"))
	}
	for _, path := range bad {
		if err := cacheInData(path, data); err == nil || !strings.Contains(err.Error(), "inside data_root") {
			t.Errorf("%s: %v", path, err)
		}
	}
	for _, good := range []string{filepath.Join(dir, "cache"), filepath.Join(dir, "x", "y", "cache"), filepath.Join(dir, "data-cache")} {
		if err := cacheInData(good, data); err != nil {
			t.Errorf("%s: %v", good, err)
		}
	}
	if err := cacheInData(filepath.Join(dir, "cache"), filepath.Join(dir, "missing")); err != nil {
		t.Errorf("a data root that is not there refused the cache: %v", err)
	}
	for _, path := range bad {
		if _, err := os.Stat(filepath.Join(path, "heavy.lock")); err == nil {
			t.Errorf("%s: the check created a file", path)
		}
	}
}

func mustStat(t *testing.T, path string) os.FileInfo {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

func TestRemoteCacheIsRefusedBeforeItIsCreated(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "nas", "cache")
	refuse := func(string) error { return errors.New("requires local disk, found smbfs") }
	if err := checkCache(path, refuse); err == nil || !strings.Contains(err.Error(), "local disk") {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(path)); err == nil {
		t.Fatal("a refused cache left a folder behind")
	}
}

func TestProfilesDirNeverResolvesIntoTheDataRoot(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	if err := os.MkdirAll(filepath.Join(data, "flights"), 0700); err != nil {
		t.Fatal(err)
	}
	toData := filepath.Join(dir, "link-to-data")
	if err := os.Symlink(data, toData); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{data, filepath.Join(data, "profiles"), toData, filepath.Join(toData, "profiles")} {
		if err := dirInData("profiles_dir", bad, data); err == nil || !strings.Contains(err.Error(), "inside data_root") {
			t.Errorf("%s: expected inside data_root error, got %v", bad, err)
		}
	}
	if err := dirInData("profiles_dir", filepath.Join(dir, "profiles"), data); err != nil {
		t.Errorf("sibling profiles_dir refused: %v", err)
	}
}
