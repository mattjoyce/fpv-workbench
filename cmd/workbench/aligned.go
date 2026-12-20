package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/align"
	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/extract"
	"github.com/mattjoyce/fpv-workbench/internal/status"
)

// cachedAligner fills status's aligned column. Align caches no report, so it
// places the session's logs again from the traces extract left, which takes
// about a second. It reads the cache as status does (never making or claiming
// it), runs no job and so never extract, and starts no tool: the decoder's
// version comes from the one status already asked for. Status bounds it with
// the deadline of every source, so a slow read is an unknown aligned column and
// exit 3, and never a hang.
type cachedAligner struct {
	cfg     config.Config
	version string
}

func (a cachedAligner) Aligned(ctx context.Context, name string, decoder status.Decoder) (map[string]status.Mark, error) {
	// Clips are left out: status has no clip column yet, and reading them would ask
	// ffmpeg for its version, which status starts no tool to do.
	opt := align.Options{Version: a.version, WithoutVideo: true, WithoutAudio: true}
	if deadline, ok := ctx.Deadline(); ok {
		opt.Deadline = max(time.Until(deadline), time.Millisecond)
	}
	// The cache is opened to read, and align is given the reader alone: it has
	// no store to write to. A cache that is not there is an empty one.
	tr, err := extract.OpenTracesReader(a.cfg, decoder)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", status.ErrDependency, err)
	}
	defer func() { _ = tr.Close() }()
	report := align.RunReader(ctx, a.cfg, name, tr, opt)
	if report.Error != "" {
		// A run that stopped says why. Exit 3 is a dependency: the data root,
		// the cache or the decoder.
		err := errors.New(report.Error)
		if report.ExitCode() == 3 {
			err = fmt.Errorf("%w: %w", status.ErrDependency, err)
		}
		return nil, err
	}
	return marksOf(report.Verdicts()), nil
}

// marksOf turns a verdict per blackbox file into the aligned column: yes with
// how it was placed, unknown when what the file needed did not answer, and no
// with the reason otherwise, such as not extracted or no radio log to pair
// with.
func marksOf(verdicts map[string]align.Verdict) map[string]status.Mark {
	marks := make(map[string]status.Mark, len(verdicts))
	for file, v := range verdicts {
		m := status.Mark{State: status.No, Reason: v.Reason, RetryMayHelp: v.RetryMayHelp}
		switch {
		case v.Placed:
			m.State = status.Yes
		case v.Down:
			m.State = status.Unknown
		}
		marks[file] = m
	}
	return marks
}
