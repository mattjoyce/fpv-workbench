package align

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/extract"
	"github.com/mattjoyce/fpv-workbench/internal/spectrum"
)

func TestDevBurst(t *testing.T) {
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
		l := tl[0]
		// the first time any motor passes 300 Hz, in seconds after the log's first frame
		to := -1.0
		for g := range l.rot[0] {
			var mx float32
			for m := 0; m < 4; m++ {
				mx = max(mx, l.rot[m][g])
			}
			if mx > 300 {
				to = float64(g) * rotStepS
				break
			}
		}
		fmt.Printf("log %v starts %d; first >300 Hz at %.2f s into the log\n", l.key, l.startMs, to)
		for _, startMs := range []int64{1796538274000, 1796538278400} {
			// recording time of that moment under this placement
			tr := float64(l.startMs-startMs)/1000 + to
			fmt.Printf("  placement %d puts it at %.1f s into the recording\n", startMs, tr)
			// the loudness (mean dB of bins 20..400) in 0.5 s steps from tr-6 to tr+6
			for dt := -6.0; dt <= 6.0; dt += 0.5 {
				j := int((tr + dt - 0.0853) / 0.025)
				if j < 0 || j >= spec.Frames {
					continue
				}
				var s float64
				fr := spec.Frame(j)
				for b := 40; b < 400; b++ {
					s += float64(fr[b]) * 0.5
				}
				fmt.Printf("    %+5.1f s  %.1f dB\n", dt, s/360-70)
			}
		}
	}
	defer func() { devHook = nil }()
	RunReader(t.Context(), cfg, os.Getenv("WB71_SESSION"), tr, Options{Version: "dev", WithoutVideo: true})
}
