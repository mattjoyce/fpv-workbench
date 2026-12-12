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
