//go:build darwin || linux

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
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
