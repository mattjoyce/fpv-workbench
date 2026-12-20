package align

import (
	"context"
	"fmt"
	"math"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/extract"
	"github.com/mattjoyce/fpv-workbench/internal/spectrum"
)

func TestDevRot(t *testing.T) {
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
	devHook = func(tl []*toneLog, spec spectrum.File) {
		for _, l := range tl {
			var all []float64
			for m := 0; m < 4; m++ {
				for _, v := range l.rot[m] {
					if v > 0 {
						all = append(all, float64(v))
					}
				}
			}
			slices.Sort(all)
			if len(all) == 0 {
				fmt.Printf("log %v start %d dur %.1f: no rotation\n", l.key, l.startMs, l.durS)
				continue
			}
			fmt.Printf("log %v start %d dur %.1f: rot n=%d p10=%.0f p50=%.0f p90=%.0f max=%.0f\n", l.key, l.startMs, l.durS, len(all), all[len(all)/10], all[len(all)/2], all[len(all)*9/10], all[len(all)-1])
		}
		_ = math.Pi
	}
	defer func() { devHook = nil }()
	RunReader(t.Context(), cfg, os.Getenv("WB71_SESSION"), tr, Options{Version: "dev", WithoutVideo: true})
}
