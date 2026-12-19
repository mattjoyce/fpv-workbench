package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/extract"
	"github.com/mattjoyce/fpv-workbench/internal/quality"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

// qualityCommand reads evidence and verified caches only. It never contacts
// Anam, reads its token, opens a writable store, or starts a media decode.
func qualityCommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("workbench quality", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("config", configPath(), "machine config file")
	var session string
	rest := args
	for len(rest) > 0 {
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			break
		}
		if session != "" {
			return errors.New("quality takes one session")
		}
		session, rest = fs.Arg(0), fs.Args()[1:]
	}
	if session == "" {
		return errors.New("usage: workbench quality <session> [--config file]")
	}
	r := quality.Report{Schema: quality.ReportSchema, Version: resolveVersion(), Session: extract.SessionName(session), Params: quality.DefaultParams(), Clips: []quality.ClipQuality{}, Unavailable: []quality.Unavailable{}}
	cfg, err := config.Load(*path, nil)
	code := exitCode(err)
	if err == nil {
		code, err = readQuality(ctx, cfg, &r)
	}
	r.OK = err == nil
	if err != nil {
		r.Error = err.Error()
	}
	if werr := writeReport(stdout, r); werr != nil {
		return werr
	}
	if err != nil {
		return exitError{code, err}
	}
	return nil
}

func qualityReadCode(err error) int {
	switch {
	case err == nil:
		return 0
	case errors.Is(err, extract.ErrNotExtracted), errors.Is(err, extract.ErrUnverified):
		// A damaged entry is rebuilt by extract, as align and events say, so
		// it is a step the caller missed, not a dependency to retry.
		return exitUsage
	case errors.Is(err, extract.ErrCache), errors.Is(err, extract.ErrNoFFmpeg), errors.Is(err, config.ErrNotAnswering), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return exitDependency
	}
	var failed *extract.FailedError
	if errors.As(err, &failed) && failed.RetryMayHelp {
		return exitDependency
	}
	return 1
}

func readQuality(ctx context.Context, cfg config.Config, r *quality.Report) (code int, err error) {
	folder, code, err := extract.ReadFolder(cfg.DataRoot, r.Session, 30*time.Second)
	if err != nil {
		return code, err
	}
	code = 0
	reader, err := extract.OpenTracesReader(cfg, nil)
	if err != nil {
		return exitDependency, err
	}
	defer func() {
		if closeErr := reader.Close(); closeErr != nil {
			code = exitDependency
			err = errors.Join(err, closeErr)
		}
	}()
	clips := []quality.Clip{}
	var issues []error
	record := func(id string, e error) {
		r.Unavailable = append(r.Unavailable, quality.Unavailable{ID: id, Reason: e.Error()})
		code = max(code, qualityReadCode(e))
		issues = append(issues, fmt.Errorf("%s: %w", id, e))
	}
	for _, ev := range folder.Evidence() {
		kind, ok := extract.Kind(ev)
		if !ok || kind != traces.KindVideo {
			continue
		}
		if ctx.Err() != nil {
			return exitDependency, ctx.Err()
		}
		file, e := reader.ReadPicture(ctx, ev)
		pic, e := qualityLog(file, e)
		if e != nil {
			record(ev.Path, e)
			continue
		}
		motionFile, e := reader.Read(ctx, ev)
		motion, e := qualityLog(motionFile, e)
		if e != nil {
			record(ev.Path+"/camera-motion", e)
		}
		c, e := quality.PictureClip(ev.Path, *pic, motion)
		if e != nil {
			record(ev.Path, e)
			continue
		}
		clips = append(clips, c)
	}
	return analyzeClips(r, clips, code, issues)
}

// analyzeClips grades the clips that could be read. A clip Analyze refuses
// fails the report with exit 1 at least, but it keeps the exit code and the
// issues the reading already found: a dependency error stays exit 3 and is
// still reported.
func analyzeClips(r *quality.Report, clips []quality.Clip, code int, issues []error) (int, error) {
	graded, err := quality.Analyze(clips, r.Params)
	if err != nil {
		return max(code, 1), errors.Join(append(issues, err)...)
	}
	r.Clips = graded
	return code, errors.Join(issues...)
}

func qualityLog(file traces.File, err error) (*traces.Log, error) {
	if err != nil {
		return nil, err
	}
	for _, log := range file.Logs {
		if log.Index == 1 {
			return &log, nil
		}
	}
	return nil, extract.ErrNotExtracted
}
