package serve

import (
	"context"
	"os"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/clip"
)

// A clip made ahead of time, as `workbench remux` makes it, is a cache hit for
// the explorer: it reaches neither the queue nor the tool, and the clip's
// source is not read.
func TestClipMadeByTheRemuxCommandIsACacheHitForServe(t *testing.T) {
	t.Parallel()
	rig := newMissRig(t, "invented clip bytes", "", false)
	v := rig.srv.views.value.Load()
	f := v.Snap.facts[typeRecording][0]
	maker := clip.Maker{Store: rig.store, Queue: rig.queue, DataRoot: rig.srv.cfg.DataRoot, CacheDir: rig.cache, Timeout: rig.srv.cfg.JobTimeout}
	job := clip.Remux(v.Tools.FFmpeg.Path, v.Tools.FFmpeg.Version)
	one := []clip.Clip{{ID: f.ID, Path: f.Path, SHA256: f.SHA256}}
	results, err := maker.Fill(context.Background(), one, job, nil)
	if err != nil || len(results) != 1 || results[0].Status != clip.Made {
		t.Fatalf("fill: %+v, %v", results, err)
	}
	key, err := remuxKey(f, v.Tools)
	if err != nil {
		t.Fatal(err)
	}
	made, err := job.Key(one[0])
	if err != nil {
		t.Fatal(err)
	}
	wantPath, _ := key.Path()
	if gotPath, _ := made.Path(); gotPath != wantPath {
		t.Fatalf("the command's entry %s is not serve's %s", gotPath, wantPath)
	}
	// The source is gone and the queue and tool must not be reached.
	if err := os.Remove(rig.clip); err != nil {
		t.Fatal(err)
	}
	calls, runs := rig.queue.calls.Load(), rig.toolRuns(t)
	w := rig.get("")
	if w.Code != 200 || w.Body.String() != toolOutput {
		t.Fatalf("serve after the command: %d %q", w.Code, w.Body.String())
	}
	if rig.queue.calls.Load() != calls || rig.toolRuns(t) != runs || runs != 1 {
		t.Fatalf("serve reached the queue (%d calls, was %d) or the tool (%d runs)", rig.queue.calls.Load(), calls, rig.toolRuns(t))
	}
	m, err := rig.store.Lookup(key)
	if err != nil || m.Result != "ok" {
		t.Fatalf("manifest under serve's key: %+v, %v", m, err)
	}
}
