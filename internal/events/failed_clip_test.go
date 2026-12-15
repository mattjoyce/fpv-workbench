package events

import (
	"log/slog"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/align"
)

func TestAClipThatFailedIsSaidSoAndAnUnplacedOneIsNot(t *testing.T) {
	t.Parallel()
	version, schema, _ := definitionCopy(t)
	checked, err := Check(version, schema)
	if err != nil {
		t.Fatal(err)
	}
	rep, c, ev := aSession(t)
	// Take out the blackbox file that fails in aSession, so the clip is the only skip.
	var kept []align.Result
	for _, res := range rep.Results {
		if res.File != brokeFile {
			kept = append(kept, res)
		}
	}
	kept = append(kept,
		align.Result{Job: align.VideoJob, File: "flights/s/evidence/video/VID00009.mov", Status: align.StatusFailed, Reason: "ffmpeg died", RetryMayHelp: true},
		align.Result{Job: align.VideoJob, File: "flights/s/evidence/video/VID00008.mov", Status: align.StatusOK, Clip: &align.ClipSummary{Outcome: "unplaced", Reason: align.ReasonNoPack}})
	rep.Results = kept
	opt := Options{Params: DefaultParams(), Log: slog.New(slog.DiscardHandler)}
	r := newReport("test", "s", opt.Params)
	assemble(t.Context(), &r, rep, c, ev, checked, opt)
	if r.ExitCode() != exitDependency || len(r.Skipped) != 1 || r.Skipped[0].File != "flights/s/evidence/video/VID00009.mov" || r.Skipped[0].Reason != "ffmpeg died" || !r.Skipped[0].RetryMayHelp {
		t.Errorf("exit %d skipped %+v", r.ExitCode(), r.Skipped)
	}
}
