package main

import (
	"context"
	"encoding/json"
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
// A session with no recordings says so on stdout and exits 0.
func remuxCommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	return remuxWith(ctx, args, stdout, stderr, nil)
}

// remuxWith is remuxCommand with the Anam reader, so a test can stand in for
// the service. A nil reader is the live one.
func remuxWith(ctx context.Context, args []string, stdout, stderr io.Writer, reader session.Reader) error {
	return remuxTuned(ctx, args, stdout, stderr, reader, nil)
}

// remuxTuned is remuxWith with a hook on the Maker, for a test that needs a
// short wait or a share that does not answer. The command passes nil.
func remuxTuned(ctx context.Context, args []string, stdout, stderr io.Writer, reader session.Reader, tune func(*clip.Maker)) error {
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
		// A session with no recordings is not a failure: there is nothing to make.
		_, err := fmt.Fprintf(stdout, "no clips in session %s\n", name)
		return err
	}
	return remuxClips(ctx, cfg, clips, stdout, stderr, tune)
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
	clips := recordings(snap)
	if want == "" {
		return clips, nil
	}
	for _, c := range clips {
		if c.ID == want {
			return []clip.Clip{c}, nil
		}
	}
	return nil, fmt.Errorf("%s is not a video recording of session %s", want, name)
}

// typeRecording is the Anam type of a recording fact.
const typeRecording = "media.recording"

// recordings lists the video recording facts of a session snapshot in the order
// Anam served them. A sound recording has no video to remux and is left out. A fact that cannot be read is kept with what it has, so the run
// can say which one failed.
func recordings(s session.Snapshot) []clip.Clip {
	var out []clip.Clip
	for _, f := range s.Facts() {
		if f.Type != typeRecording {
			continue
		}
		var p struct {
			ID     string `json:"id"`
			Path   string `json:"path"`
			SHA256 string `json:"sha256"`
			Kind   string `json:"kind"`
		}
		_ = json.Unmarshal([]byte(f.Payload), &p) // A bad payload leaves the fields empty, and the run reports the clip.
		if p.Kind == "sound" {
			continue
		}
		out = append(out, clip.Clip{ID: p.ID, Path: p.Path, SHA256: p.SHA256})
	}
	return out
}

func remuxClips(ctx context.Context, cfg config.Config, clips []clip.Clip, stdout, stderr io.Writer, tune func(*clip.Maker)) (err error) {
	ffmpeg, version, err := video.Version(ctx, cfg.FFmpeg)
	if err != nil {
		return exitError{exitDependency, fmt.Errorf("ffmpeg unavailable: %w", err)}
	}
	// The explorer resolves its ffmpeg the same way. The operator can compare.
	if _, e := fmt.Fprintf(stderr, "remux: ffmpeg %s, %s\n", ffmpeg, version); e != nil {
		return e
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
	if tune != nil {
		tune(&maker)
	}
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
	tally := fmt.Sprintf("%d made, %d cached, %d failed", counts[clip.Made], counts[clip.Cached], counts[clip.Failed])
	// The failure is reported once, by the error: main prints it. Only a run
	// that ends well says its tally here.
	switch {
	case runErr != nil:
		return errors.Join(out, exitError{exitDependency, fmt.Errorf("remux stopped at clip %d of %d (%s): %w", len(results), len(clips), tally, runErr)})
	case counts[clip.Failed] > 0:
		return errors.Join(out, exitError{1, fmt.Errorf("remux: %d of %d clips failed (%s)", counts[clip.Failed], len(clips), tally)})
	}
	_, e := fmt.Fprintf(stderr, "remux: %s of %d\n", tally, len(clips))
	return errors.Join(out, e)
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
	if r.Status == clip.Failed && r.Retryable {
		line += " (retryable)"
	}
	return line
}
