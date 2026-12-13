package session

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/config"
)

func historicalRoot(t *testing.T) string {
	t.Helper()
	cfg := os.Getenv("FPV_WORKBENCH_CONFIG")
	if cfg == "" {
		cfg = "../../config.yaml"
	}
	loaded, err := config.Load(cfg, nil)
	if errors.Is(err, fs.ErrNotExist) {
		t.Skip("no data root configured")
	}
	if err != nil {
		t.Fatal(err)
	}
	root := loaded.DataRoot
	ready := make(chan error, 1)
	go func() { _, err := os.ReadDir(root); ready <- err }()
	select {
	case err := <-ready:
		if err != nil {
			t.Skipf("data root unavailable: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Skip("data root not answering")
	}
	return root
}

func TestHistoricalFolders(t *testing.T) {
	t.Parallel()
	root := historicalRoot(t)
	for _, day := range []string{"2026-12-12", "2026-12-11", "2026-12-06"} {
		t.Run(day, func(t *testing.T) {
			t.Parallel()
			matches, err := filepath.Glob(filepath.Join(root, "flights", day+"-*"))
			if err != nil || len(matches) != 1 {
				t.Fatalf("expected one folder for %s, got %d: %v", day, len(matches), err)
			}
			f, err := ReadFolder(root, filepath.Base(matches[0]))
			if err != nil {
				t.Fatal(err)
			}
			s, err := Build(f, Snapshot{})
			if err != nil {
				t.Fatal(err)
			}
			videos := map[string]bool{}
			hashed := 0
			for _, file := range s.Folder().Evidence() {
				if file.SHA256 != "" {
					hashed++
				}
				switch strings.ToLower(filepath.Ext(file.Path)) {
				case ".mp4", ".mov", ".avi", ".mkv":
					videos[file.Path] = true
				}
			}
			if hashed == 0 {
				t.Fatal("no declared checksums")
			}
			if day == "2026-12-11" {
				if len(videos) != 0 {
					t.Fatalf("found %d videos", len(videos))
				}
				return
			}
			checkPlacements(t, root, day, videos)
		})
	}
}

func checkPlacements(t *testing.T, root, day string, videos map[string]bool) {
	t.Helper()
	var oracle struct {
		Recordings []struct {
			Path   string
			Timing struct{ Basis, Earliest, Latest string }
		}
	}
	if err := json.Unmarshal(readFile(t, filepath.Join(root, "anam", "placements-"+day+".json")), &oracle); err != nil {
		t.Fatal(err)
	}
	bounded, placed := 0, 0
	for _, r := range oracle.Recordings {
		if !strings.EqualFold(filepath.Ext(r.Path), ".mov") {
			continue
		}
		if !videos[r.Path] {
			t.Fatal("placed clip missing from inventory")
		}
		delete(videos, r.Path)
		placed++
		if r.Timing.Basis == "bounded" {
			a, e1 := time.Parse(time.RFC3339, r.Timing.Earliest)
			b, e2 := time.Parse(time.RFC3339, r.Timing.Latest)
			if e1 != nil || e2 != nil || !a.Before(b) {
				t.Fatal("invalid bounds")
			}
			bounded++
		}
	}
	if day == "2026-12-12" && placed != 5 {
		t.Fatalf("got %d placed clips, want five", placed)
	}
	if day == "2026-12-06" && bounded == 0 {
		t.Fatal("expected a bounded clip")
	}
	t.Logf("%d placed clips, %d bounded", placed, bounded)
}
