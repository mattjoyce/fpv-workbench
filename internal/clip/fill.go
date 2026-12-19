package clip

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/mattjoyce/fpv-workbench/internal/resolver"
	"github.com/mattjoyce/fpv-workbench/internal/session"
)

// TypeRecording is the Anam type of a recording fact.
const TypeRecording = "media.recording"

// Recordings lists the recording facts of a session snapshot in the order Anam
// served them. A fact that cannot be read is kept with what it has, so Fill can
// say which one failed.
func Recordings(s session.Snapshot) []Clip {
	var out []Clip
	for _, f := range s.Facts() {
		if f.Type != TypeRecording {
			continue
		}
		var p struct {
			ID     string `json:"id"`
			Path   string `json:"path"`
			SHA256 string `json:"sha256"`
		}
		_ = json.Unmarshal([]byte(f.Payload), &p) // A bad payload leaves the fields empty, and Fill reports the clip.
		out = append(out, Clip{ID: p.ID, Path: p.Path, SHA256: p.SHA256})
	}
	return out
}

// Status says what Fill did for one clip.
type Status string

// What Fill reports for a clip.
const (
	Made   Status = "made"
	Cached Status = "cached"
	Failed Status = "failed"
)

// Result is the outcome for one clip. Reason is set when it failed.
type Result struct {
	Clip   Clip
	Status Status
	Reason string
}

// Fill makes the job's output for each clip, one at a time in order. A clip
// whose output is already cached is skipped without reading the share, hashing
// or taking the heavy slot. Each is reported to each, if it is not nil, as it
// ends. A clip that fails does not stop the others. Fill stops, with the error,
// when ctx ends or the job worker cannot take work, since every later clip
// would fail the same way.
func (m Maker) Fill(ctx context.Context, clips []Clip, job Job, each func(Result)) ([]Result, error) {
	var results []Result
	for _, c := range clips {
		if err := ctx.Err(); err != nil {
			return results, err
		}
		r, err := m.one(ctx, c, job)
		results = append(results, r)
		if each != nil {
			each(r)
		}
		if err != nil {
			return results, err
		}
	}
	return results, nil
}

// one returns an error only when the run cannot go on.
func (m Maker) one(ctx context.Context, c Clip, job Job) (Result, error) {
	fail := func(err error) Result { return Result{Clip: c, Status: Failed, Reason: oneLine(err.Error())} }
	if !resolver.ValidEvidencePath(c.Path) {
		return fail(errors.New("the recording fact has no usable path")), nil
	}
	key, err := job.Key(c)
	if err != nil {
		return fail(err), nil
	}
	has, err := m.Has(key)
	if err != nil {
		return fail(err), nil
	}
	if has {
		return Result{Clip: c, Status: Cached}, nil
	}
	err = m.Make(ctx, c, key, job.Run)
	switch {
	case err == nil:
		return Result{Clip: c, Status: Made}, nil
	case ctx.Err() != nil:
		return fail(ctx.Err()), ctx.Err()
	case errors.Is(err, ErrUnavailable):
		return fail(err), err
	}
	return fail(err), nil
}

// oneLine keeps a tool's multi-line message on one line.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
