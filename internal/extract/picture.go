package extract

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	"github.com/mattjoyce/fpv-workbench/internal/picture"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
	"github.com/mattjoyce/fpv-workbench/internal/video"
)

func (e *extractor) measurePicture(ctx context.Context, rel string, st *staged, out *os.File) (err error) {
	work, err := e.workDir()
	if err != nil {
		return jobs.Transient(err)
	}
	defer func() { err = errors.Join(err, os.RemoveAll(work)) }()
	name := filepath.Join(work, "clip"+filepath.Ext(rel))
	if err := copyClip(name, rel, st); err != nil {
		return err
	}
	l, err := pictureLog(ctx, video.Tools{FFmpeg: e.ffmpeg, FFprobe: e.ffprobe}, name)
	if err != nil {
		return err
	}
	return traces.Write(out, traces.File{Kind: traces.KindPicture, Logs: []traces.Log{l}})
}

// pictureLog measures a clip's frames on several cores. A frame's measures
// depend on that frame and the one before and nothing else, so the trace is the
// same whatever order they finish in.
func pictureLog(ctx context.Context, tools video.Tools, name string) (traces.Log, error) {
	var l traces.Log
	var pass *pairPass[picture.Stats]
	info, frames, err := video.StreamYUV(ctx, tools, name, func(info video.Info, b []byte) {
		if pass == nil {
			l = picture.NewLog(info.Width, info.Height, info.FPSNum, info.FPSDen)
			pass = newPairPass(
				func(frame, previous []byte) (picture.Stats, error) { return measureFrame(info, frame, previous) },
				func(s picture.Stats) {
					picture.Append(&l, int64(l.Rows)*1_000_000*int64(info.FPSDen)/int64(info.FPSNum), s)
				})
		}
		pass.push(b)
	})
	// The pass is closed before any return, so no measure is left running.
	var measureErr error
	if pass != nil {
		measureErr = pass.close()
	}
	if err != nil {
		return traces.Log{}, err
	}
	if measureErr != nil {
		return traces.Log{}, measureErr
	}
	l.DurationUs = int64(frames) * 1_000_000 * int64(info.FPSDen) / int64(info.FPSNum)
	if info.Frames == 0 {
		l.Notes = append(l.Notes, "the container does not count its frames, so the number of pictures ffmpeg gave was not checked against it")
	}
	return l, nil
}

// measureFrame measures one decoded frame against the frame before it, which is
// nil for the first.
func measureFrame(info video.Info, frame, previous []byte) (picture.Stats, error) {
	f := planes(info, frame)
	var before picture.Frame
	if previous != nil {
		before = planes(info, previous)
	}
	s, err := picture.Measure(f, before.Y)
	if err != nil {
		return picture.Stats{}, err
	}
	s.ChromaBurst, err = picture.ChromaBurst(f, before.Y, before.Cb, before.Cr)
	if err != nil {
		return picture.Stats{}, err
	}
	return s, nil
}

// planes splits a tightly packed yuv420p frame into its planes.
func planes(info video.Info, b []byte) picture.Frame {
	ysize, csize := info.Width*info.Height, ((info.Width+1)/2)*((info.Height+1)/2)
	return picture.Frame{Width: info.Width, Height: info.Height, Y: b[:ysize], Cb: b[ysize : ysize+csize], Cr: b[ysize+csize:]}
}
