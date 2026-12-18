package clean

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
)

func (p *pipeline) execute(ctx context.Context, cancel context.CancelFunc, decoded io.Reader, encoded io.WriteCloser) (*frameWriter, stageResult, stageResult, int) {
	pre, readDone := p.preprocess(ctx, cancel, decoded)
	jobs := make(chan frameWindow, cap(p.jobSem))
	results := p.workers(ctx, jobs)
	writer := &frameWriter{p: p, blender: newTemporalAdaptiveBlender(p.meta, p.geom), osd: newOSDCompositor(p.meta, p.osd, p.cfg.OSDRestore), tmp: make([]byte, p.meta.N)}
	written := make(chan stageResult, 1)
	go func() { written <- writer.writeOrdered(ctx, cancel, encoded, results) }()
	mono := p.orderFrames(ctx, pre, jobs)
	close(jobs)
	return writer, <-readDone, <-written, mono
}

func (p *pipeline) preprocess(ctx context.Context, cancel context.CancelFunc, r io.Reader) (<-chan *frame, <-chan stageResult) {
	raw := make(chan *frame, cap(p.preSem))
	ready := make(chan *frame, cap(p.preSem))
	done := make(chan stageResult, 1)
	failures := make(chan error, max(2, p.cfg.Workers/2))
	var wg sync.WaitGroup
	for range cap(failures) {
		wg.Go(func() {
			for f := range raw {
				if ctx.Err() != nil {
					<-p.preSem
					continue
				}
				if err := analyzeAndNotch(f, p.meta, p.osd); err != nil {
					failures <- err
					cancel()
					<-p.preSem
					continue
				}
				select {
				case ready <- f:
				case <-ctx.Done():
					<-p.preSem
				}
			}
		})
	}
	go func() {
		result := p.readFrames(ctx, cancel, r, raw)
		close(raw)
		wg.Wait()
		close(failures)
		for err := range failures {
			result.err = errors.Join(result.err, err)
		}
		close(ready)
		done <- result
	}()
	return ready, done
}

func (p *pipeline) readFrames(ctx context.Context, cancel context.CancelFunc, r io.Reader, raw chan<- *frame) (result stageResult) {
	rd := bufio.NewReaderSize(r, 1<<20)
	for idx := 0; ; idx++ {
		select {
		case p.preSem <- struct{}{}:
		case <-ctx.Done():
			return result
		}
		f, err := readFrame(rd, p.meta, idx)
		if err != nil {
			<-p.preSem
			if !errors.Is(err, io.EOF) && ctx.Err() == nil {
				result.err = err
				cancel()
			}
			return result
		}
		result.n++
		select {
		case raw <- f:
		case <-ctx.Done():
			<-p.preSem
			return result
		}
	}
}

func readFrame(r io.Reader, m videoMeta, idx int) (*frame, error) {
	f := &frame{Idx: idx, Y: make([]byte, m.N), Cb: make([]byte, m.CN), Cr: make([]byte, m.CN), NotchedY: make([]byte, m.N), OSD: make([]byte, m.N)}
	for plane, data := range [][]byte{f.Y, f.Cb, f.Cr} {
		if _, err := io.ReadFull(r, data); err != nil {
			if plane == 0 && errors.Is(err, io.EOF) {
				return nil, io.EOF
			}
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}
			return nil, fmt.Errorf("decode frame %d plane %d: %w", idx, plane, err)
		}
	}
	return f, nil
}

func (p *pipeline) workers(ctx context.Context, jobs <-chan frameWindow) <-chan *outBuf {
	results := make(chan *outBuf, cap(p.jobSem))
	var wg sync.WaitGroup
	for range p.cfg.Workers {
		wg.Go(func() {
			sc := newScratch(p.meta)
			for win := range jobs {
				if ctx.Err() != nil {
					<-p.jobSem
					continue
				}
				out, healed, active := processFrame(sc, win, p.meta, p.gt, p.cfg, p.geom, p.osd, &p.pool)
				p.healed.Add(healed)
				if active {
					p.gyroActive.Add(1)
				}
				select {
				case results <- out:
				case <-ctx.Done():
					p.recycle(out)
				}
			}
		})
	}
	go func() { wg.Wait(); close(results) }()
	return results
}

func (p *pipeline) recycle(out *outBuf) {
	out.Cur, out.OSDScores = nil, nil
	p.pool.Put(out)
	<-p.jobSem
}
