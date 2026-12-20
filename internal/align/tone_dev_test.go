package align

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/extract"
)

// TestDevAudio runs the whole align on a copy of a real cache and folder. It is
// a developer's tool and skips unless WB71_DEV names the copy.
func TestDevAudio(t *testing.T) {
	dir := os.Getenv("WB71_DEV")
	if dir == "" {
		t.Skip("WB71_DEV is not set")
	}
	cfg := config.Config{DataRoot: dir + "/root", CacheDir: dir + "/cache", JobTimeout: time.Minute}
	tr, err := extract.OpenTracesReader(cfg, func(context.Context) (string, error) { return "built Dec  5 2026 09:31:06, sha256:1603647052ba", nil })
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tr.Close() }()
	start := time.Now()
	r := RunReader(t.Context(), cfg, os.Getenv("WB71_SESSION"), tr, Options{Version: "dev", WithoutVideo: true})
	t.Logf("took %s", time.Since(start))
	for _, res := range r.Results {
		if res.Job == AudioJob {
			b, _ := json.MarshalIndent(res, "", " ")
			_ = os.WriteFile(dir+"/audio-result.json", b, 0o600)
			t.Logf("%s", b)
		}
	}
	t.Logf("summary %+v err %q", r.Summary, r.Error)
}
