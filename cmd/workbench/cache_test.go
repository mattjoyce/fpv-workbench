//go:build darwin || linux

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/jobs"
)

func TestCacheCommands(t *testing.T) {
	clearMachineEnv(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	writeFixture(t, path, fmt.Sprintf("data_root: data\nanam_url: http://localhost\nlisten_address: localhost:8810\ncache_dir: %s\nworker_restarts: 2\n", filepath.Join(dir, "cache")))
	cfg, err := config.Load(path, nil)
	if err != nil || cfg.WorkerRestarts != 2 {
		t.Fatal(cfg, err)
	}
	var out bytes.Buffer
	call := func(args ...string) error {
		out.Reset()
		return run(append(append([]string{"cache"}, args...), "--config", path), &out, io.Discard)
	}
	if err = call("show", "--json"); err != nil {
		t.Fatal(err)
	}
	var r jobs.Summary
	if err = json.Unmarshal(out.Bytes(), &r); err != nil || r.Schema != "workbench.cache.show/1" || r.Bytes != 0 {
		t.Fatal(r, err)
	}
	if err = call("show"); err != nil || !strings.Contains(out.String(), "0 entries") {
		t.Fatal(out.String(), err)
	}
	for _, args := range [][]string{{"prune", "--all"}, {"prune", "--older-than", "48h"}} {
		if err = call(args...); err != nil {
			t.Fatal(args, err)
		}
	}
	for _, args := range [][]string{{"prune"}, {"prune", "--all", "--older-than", "2h"}, {"prune", "--older-than", "-1s"}, {"bad"}} {
		if err = call(args...); err == nil {
			t.Fatal(args)
		}
	}
}

// Every command loads the config, so every command refuses a cache that resolves
// into the data root, and nothing is created there.
func TestCacheInsideTheDataRootIsRefusedByEveryCommand(t *testing.T) {
	clearMachineEnv(t)
	dir := t.TempDir()
	flights := filepath.Join(dir, "data", "flights")
	if err := os.MkdirAll(flights, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "cache")
	if err := os.Symlink(flights, link); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.yaml")
	writeFixture(t, path, "data_root: data\nanam_url: http://localhost\nlisten_address: localhost:8810\ncache_dir: cache\n")
	for _, args := range [][]string{{"cache", "prune", "--all"}, {"cache", "show"}, {"extract", "none"}, {"config", "check"}} {
		var out bytes.Buffer
		err := run(append(args, "--config", path), &out, io.Discard)
		if err == nil || exitCode(err) != 2 || !strings.Contains(err.Error()+out.String(), "inside data_root") {
			t.Errorf("%v: %v (exit %d)\n%s", args, err, exitCode(err), &out)
		}
	}
	if left, err := os.ReadDir(flights); err != nil || len(left) != 0 {
		t.Fatalf("a refused cache left files in the data root: %v %v", left, err)
	}
}

type cacheJSON struct {
	Schema  string
	Version string
	OK      bool
	Error   string
	Removed int
	Entries int
}

func cacheConfig(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "config.yaml")
	writeFixture(t, path, "data_root: data\nanam_url: http://localhost\nlisten_address: localhost:8810\ncache_dir: cache\n")
	return path
}

// callCache runs a cache command and decodes the one JSON document on stdout.
func callCache(t *testing.T, config string, args ...string) (cacheJSON, int) {
	t.Helper()
	var out bytes.Buffer
	err := run(append(append([]string{"cache"}, args...), "--config", config), &out, io.Discard)
	var r cacheJSON
	if jerr := json.Unmarshal(out.Bytes(), &r); jerr != nil {
		t.Fatalf("%v: stdout is not one JSON document: %v\n%s", args, jerr, &out)
	}
	return r, exitCode(err)
}

// cache show --json and cache prune follow the CLI report contract: a schema and
// a version, a JSON document on failure too, and the exit codes.
func TestCacheReportsFollowTheContract(t *testing.T) {
	clearMachineEnv(t)
	dir := t.TempDir()
	path := cacheConfig(t, dir)
	entry := filepath.Join(dir, "cache", "v1", "noop", strings.Repeat("ab", 32))
	if err := os.MkdirAll(entry, 0o700); err != nil {
		t.Fatal(err)
	}

	show, code := callCache(t, path, "show", "--json")
	if code != 0 || show.Schema != "workbench.cache.show/1" || show.Version != resolveVersion() || show.Version == "" || !show.OK || show.Error != "" {
		t.Fatalf("show: %+v exit %d", show, code)
	}
	if prune, code := callCache(t, path, "prune", "--older-than", "48h"); code != 0 || prune.Schema != "workbench.cache.prune/1" || prune.Version != resolveVersion() || !prune.OK || prune.Removed != 0 {
		t.Fatalf("prune a day old: %+v exit %d", prune, code)
	}
	if prune, code := callCache(t, path, "prune", "--all"); code != 0 || !prune.OK || prune.Removed != 1 {
		t.Fatalf("prune all: %+v exit %d", prune, code)
	}
	if _, err := os.Stat(entry); err == nil {
		t.Fatal("prune --all left the entry")
	}

	// Config that does not load: exit 2, and the error is in the document.
	missing := filepath.Join(dir, "nowhere.yaml")
	for _, args := range [][]string{{"show", "--json"}, {"prune", "--all"}} {
		r, code := callCache(t, missing, args...)
		if code != 2 || r.OK || r.Error == "" || r.Schema == "" || r.Version == "" {
			t.Errorf("%v with no config: %+v exit %d", args, r, code)
		}
	}

	// A directory that is not a cache is refused, and its files are left alone.
	tree := filepath.Join(dir, "tree")
	source := filepath.Join(tree, "v1", "handlers", "users", "main.go")
	if err := os.MkdirAll(filepath.Dir(source), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("package users\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "other.yaml")
	writeFixture(t, other, "data_root: data\nanam_url: http://localhost\nlisten_address: localhost:8810\ncache_dir: tree\n")
	for _, args := range [][]string{{"show", "--json"}, {"prune", "--all"}} {
		if r, code := callCache(t, other, args...); code != 2 || r.OK || !strings.Contains(r.Error, "not a workbench cache") {
			t.Errorf("%v on a source tree: %+v exit %d", args, r, code)
		}
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatalf("prune touched a source tree: %v", err)
	}

	// Another process holds the heavy slot: exit 3.
	lock, err := os.OpenFile(filepath.Join(dir, "cache", "heavy.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lock.Close() })
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if r, code := callCache(t, path, "prune", "--all"); code != 3 || r.OK || !strings.Contains(r.Error, "busy") {
		t.Fatalf("prune with the slot held: %+v exit %d", r, code)
	}
}
