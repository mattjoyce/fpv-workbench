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

func pictureLog(ctx context.Context, tools video.Tools, name string) (traces.Log, error) {
	var l traces.Log
	var previous []byte
	var previousCb, previousCr []byte
	var measureErr error
	info, frames, err := video.StreamYUV(ctx, tools, name, func(info video.Info, b []byte) {
		if measureErr != nil {
			return
		}
		if previous == nil {
			l = picture.NewLog(info.Width, info.Height, info.FPSNum, info.FPSDen)
		}
		ysize, csize := info.Width*info.Height, ((info.Width+1)/2)*((info.Height+1)/2)
		f := picture.Frame{Width: info.Width, Height: info.Height, Y: b[:ysize], Cb: b[ysize : ysize+csize], Cr: b[ysize+csize:]}
		s, err := picture.Measure(f, previous)
		if err != nil {
			measureErr = err
			return
		}
		s.ChromaBurst, err = picture.ChromaBurst(f, previous, previousCb, previousCr)
		if err != nil {
			measureErr = err
			return
		}
		s.RowShift, err = picture.RowShift(f, previous)
		if err != nil {
			measureErr = err
			return
		}
		picture.Append(&l, int64(l.Rows)*1_000_000*int64(info.FPSDen)/int64(info.FPSNum), s)
		if previous == nil {
			previous = make([]byte, ysize)
			previousCb = make([]byte, csize)
			previousCr = make([]byte, csize)
		}
		copy(previous, f.Y)
		copy(previousCb, f.Cb)
		copy(previousCr, f.Cr)
	})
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
