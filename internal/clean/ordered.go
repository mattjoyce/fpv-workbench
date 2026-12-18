package clean

import (
	"bufio"
	"context"
	"errors"
	"io"
)

// rollingWindow has one owner, the pre-stage's ordered consumer.
type rollingWindow struct {
	frames     []*frame
	base, emit int
}

func (p *pipeline) orderFrames(ctx context.Context, pre <-chan *frame, jobs chan<- frameWindow) int {
	pending := make(map[int]*frame)
	next, mono := 0, 0
	var window rollingWindow
	for f := range pre {
		if ctx.Err() != nil {
			<-p.preSem
			continue
		}
		pending[f.Idx] = f
		for {
			f, ok := pending[next]
			if !ok {
				break
			}
			delete(pending, next)
			<-p.preSem
			if f.IsMono {
				mono++
			}
			window.frames = append(window.frames, f)
			next++
			p.emitReady(ctx, &window, jobs, false)
		}
	}
	p.emitReady(ctx, &window, jobs, true)
	return mono
}

func (p *pipeline) emitReady(ctx context.Context, w *rollingWindow, jobs chan<- frameWindow, eof bool) {
	for ctx.Err() == nil {
		pos := w.emit - w.base
		if pos >= len(w.frames) || !eof && len(w.frames)-1-pos < maxLookRad {
			return
		}
		fw := windowAt(w.frames, pos)
		select {
		case p.jobSem <- struct{}{}:
		case <-ctx.Done():
			return
		}
		select {
		case jobs <- fw:
		case <-ctx.Done():
			<-p.jobSem
			return
		}
		w.emit++
		if keep := w.emit - maxLookRad - 2; keep > w.base {
			drop := min(keep-w.base, len(w.frames))
			w.frames = w.frames[drop:]
			w.base += drop
		}
	}
}

func windowAt(frames []*frame, pos int) frameWindow {
	cur := frames[pos]
	fw := frameWindow{Idx: cur.Idx, Cur: cur}
	for slot, k := range [5]int{-2, -1, 0, 1, 2} {
		if j := pos + k; j >= 0 && j < len(frames) {
			fw.Nbrs5[slot] = frames[j]
		}
	}
	if !cur.IsMono {
		return fw
	}
	for d := 2; d <= maxLookRad; d++ {
		for _, sign := range [2]int{-1, 1} {
			j := pos + sign*d
			if j >= 1 && j < len(frames)-1 && !frames[j].IsMono && !frames[j-1].IsMono && !frames[j+1].IsMono && frames[j].Sat > 8 && frames[j].Sat < 32 {
				fw.ColorRef, fw.ColorDist = frames[j], d
				return fw
			}
		}
	}
	return fw
}

// frameWriter alone advances temporal policy, grades, restores OSD and writes.
type frameWriter struct {
	p       *pipeline
	blender *temporalAdaptiveBlender
	osd     *osdCompositor
	tmp     []byte
}

func (w *frameWriter) writeOrdered(ctx context.Context, cancel context.CancelFunc, encoded io.WriteCloser, results <-chan *outBuf) (result stageResult) {
	wr := bufio.NewWriterSize(encoded, 1<<20)
	pending := make(map[int]*outBuf)
	defer func() {
		for _, out := range pending {
			w.p.recycle(out)
		}
	}()
	for out := range results {
		if result.err != nil || ctx.Err() != nil {
			w.p.recycle(out)
			continue
		}
		pending[out.Idx] = out
		for {
			out, ok := pending[result.n]
			if !ok {
				break
			}
			delete(pending, result.n)
			result.err = w.writeFrame(wr, out)
			w.p.recycle(out)
			if result.err != nil {
				cancel()
				break
			}
			result.n++
		}
	}
	if result.err == nil && ctx.Err() == nil {
		result.err = wr.Flush()
		if result.err != nil {
			cancel()
		}
	}
	result.err = errors.Join(result.err, encoded.Close())
	return result
}

func (w *frameWriter) writeFrame(wr io.Writer, out *outBuf) error {
	if _, _, err := w.blender.Step(out.Idx, out.Cur, out.Y, out.Cb, out.Cr, out.RawLuma, out.RawChroma); err != nil {
		return err
	}
	w.p.grade.ApplyScene(out.Y, out.Cb, out.Cr, w.p.meta.W, w.p.meta.H, w.tmp)
	w.osd.Composite(out.Cur, out.Y, out.Cb, out.Cr, out.OSDScores)
	for _, plane := range [][]byte{out.Y, out.Cb, out.Cr} {
		if _, err := wr.Write(plane); err != nil {
			return err
		}
	}
	return nil
}
