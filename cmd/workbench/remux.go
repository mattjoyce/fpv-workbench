package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/anam"
	"github.com/mattjoyce/fpv-workbench/internal/clip"
	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/extract"
	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	"github.com/mattjoyce/fpv-workbench/internal/resolver"
	"github.com/mattjoyce/fpv-workbench/internal/session"
	"github.com/mattjoyce/fpv-workbench/internal/video"
)

const remuxUsage = "usage: workbench remux <session> [--clip rec:<id>] [--config file]"

var recordingID = regexp.MustCompile(`^(rec:)?[0-9a-f]{12}$`)

// remuxCommand makes the explorer's remuxed copy of each clip of a session in the
// cache, so that `workbench serve` opens it from there and never pays for the
// copy off the share, the digest check and the remux. The output is the same
// cache entry the explorer would make, under the same key. It makes one clip at
// a time through the heavy slot, so it runs beside a serving explorer. A clip
// already made is skipped without reading the share. Each clip is one line on
// stdout, and the exit code is 1 when a clip failed and 3 when the run stopped.
func remuxCommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	return remuxWith(ctx, args, stdout, stderr, nil)
}

// remuxWith is remuxCommand with the Anam reader, so a test can stand in for
// the service. A nil reader is the live one.
func remuxWith(ctx context.Context, args []string, stdout, stderr io.Writer, reader session.Reader) error {
	fs := flag.NewFlagSet("workbench remux", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("config", configPath(), "machine config file")
	only := fs.String("clip", "", "make only this recording, as rec:<12 hex digits>")
	// The flags may follow the session, as in `remux <session> --clip rec:...`.
	var name string
	rest := args
	for len(rest) > 0 {
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			break
		}
		if name != "" {
			return errors.New("remux takes one session")
		}
		name, rest = fs.Arg(0), fs.Args()[1:]
	}
	name = extract.SessionName(name)
	if name == "" || strings.Contains(name, "/") || !resolver.ValidEvidencePath(name) {
		return errors.New(remuxUsage)
	}
	want := *only
	if want != "" {
		if !recordingID.MatchString(want) {
			return errors.New("--clip takes a recording id such as rec:0123456789ab")
		}
		want = "rec:" + strings.TrimPrefix(want, "rec:")
	}
	cfg, err := config.Load(*path, nil)
	if err != nil {
		return err
	}
	clips, err := sessionClips(ctx, cfg, name, want, reader)
	if err != nil {
		return err
	}
	if len(clips) == 0 {
		_, err := fmt.Fprintf(stderr, "remux: %s has no recordings on Anam\n", name)
		return err
	}
	return remuxClips(ctx, cfg, clips, stdout, stderr)
}

// sessionClips reads the session's recordings from Anam, or the one asked for.
func sessionClips(ctx context.Context, cfg config.Config, name, want string, reader session.Reader) ([]clip.Clip, error) {
	if reader == nil {
		c, err := anam.New(cfg.AnamURL, cfg.TokenFile, 10*time.Second)
		if err != nil {
			return nil, err
		}
		defer c.Close()
		reader = anam.NewReader(c)
	}
	readCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	snap, err := reader.ReadSnapshot(readCtx, "session:"+name)
	if err != nil {
		return nil, exitError{exitDependency, fmt.Errorf("reading the session from Anam: %w", err)}
	}
	if len(snap.Facts()) == 0 {
		return nil, fmt.Errorf("Anam holds no session %s", name) //nolint:staticcheck // Anam is the service's proper name.
	}
	clips := clip.Recordings(snap)
	if want == "" {
		return clips, nil
	}
	for _, c := range clips {
		if c.ID == want {
			return []clip.Clip{c}, nil
		}
	}
	return nil, fmt.Errorf("%s is not a recording of session %s", want, name)
}

func remuxClips(ctx context.Context, cfg config.Config, clips []clip.Clip, stdout, stderr io.Writer) (err error) {
	ffmpeg, version, err := video.Version(ctx, cfg.FFmpeg)
	if err != nil {
		return exitError{exitDependency, fmt.Errorf("ffmpeg unavailable: %w", err)}
	}
	store, err := jobs.Open(cfg.CacheDir)
	if err != nil {
		return exitError{exitDependency, err}
	}
	defer func() { err = errors.Join(err, store.Close()) }()
	queue, err := jobs.NewQueue(store, jobs.Policy{Timeout: cfg.JobTimeout, Restarts: cfg.WorkerRestarts, Window: cfg.WorkerRestartWindow})
	if err != nil {
		return err
	}
	defer queue.Close()
	// Closing the queue is what stops a running ffmpeg, so a signal closes it.
	// Do waits for the worker to let go of the job, and Close is what lets it.
	defer context.AfterFunc(ctx, queue.Close)()
	maker := clip.Maker{Store: store, Queue: queue, DataRoot: cfg.DataRoot, CacheDir: cfg.CacheDir, Timeout: cfg.JobTimeout}
	var out error
	results, runErr := maker.Fill(ctx, clips, clip.Remux(ffmpeg, version), func(r clip.Result) {
		if _, e := fmt.Fprintln(stdout, resultLine(r)); e != nil {
			out = errors.Join(out, e)
		}
	})
	counts := map[clip.Status]int{}
	for _, r := range results {
		counts[r.Status]++
	}
	if _, e := fmt.Fprintf(stderr, "remux: %d made, %d cached, %d failed of %d\n", counts[clip.Made], counts[clip.Cached], counts[clip.Failed], len(clips)); e != nil {
		out = errors.Join(out, e)
	}
	switch {
	case runErr != nil:
		return errors.Join(out, exitError{exitDependency, fmt.Errorf("remux stopped after %d of %d clips: %w", len(results), len(clips), runErr)})
	case counts[clip.Failed] > 0:
		return errors.Join(out, exitError{1, fmt.Errorf("remux: %d of %d clips failed", counts[clip.Failed], len(clips))})
	}
	return out
}

func resultLine(r clip.Result) string {
	id := r.Clip.ID
	if id == "" {
		id = "-"
	}
	line := fmt.Sprintf("%-6s  %s  %s", r.Status, id, r.Clip.Path)
	if r.Reason != "" {
		line += "  " + r.Reason
	}
	return line
}
