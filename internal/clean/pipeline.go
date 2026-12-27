package clean

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/grade"
	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	"github.com/mattjoyce/fpv-workbench/internal/video"
)

// Report describes a completed clean operation and its derived output.
type Report struct {
	Input               string  `json:"input"`
	Output              string  `json:"output"`
	Width               int     `json:"width"`
	Height              int     `json:"height"`
	FPS                 float64 `json:"fps"`
	Mode                string  `json:"mode"`
	Grid                int     `json:"grid"`
	Grade               string  `json:"grade"`
	Encoder             string  `json:"encoder"`
	Workers             int     `json:"workers"`
	GyroSpans           int     `json:"gyro_spans"`
	Frames              int     `json:"frames"`
	MonoFrames          int     `json:"mono_frames"`
	GyroActiveFrames    int64   `json:"gyro_active_frames"`
	RainbowRows         int64   `json:"rainbow_rows_healed"`
	OSDCells            int     `json:"osd_cells"`
	OSDStaticCells      int     `json:"osd_static_cells"`
	OSDRestoredCells    int64   `json:"osd_restored_cells"`
	AvgLumaCleanedPct   float64 `json:"avg_luma_cleaned_pct"`
	AvgChromaCleanedPct float64 `json:"avg_chroma_cleaned_pct"`
	ElapsedMs           int64   `json:"elapsed_ms"`
	ThroughputFPS       float64 `json:"throughput_fps"`
	OutputBytes         int64   `json:"output_bytes"`
}

// pipeline holds immutable clip inputs and bounded stage channels. Workers own
// their scratch. The writer alone owns the blender and OSD restoration cache.
type pipeline struct {
	meta               videoMeta
	cfg                Config
	gt                 gyroTimeline
	osd                *osdMap
	grade              grade.LUT
	geom               gridGeometry
	pool               sync.Pool
	preSem, jobSem     chan struct{}
	healed, gyroActive atomic.Int64
}

type stageResult struct {
	n   int
	err error
}

type toolPipe struct {
	endpoint *os.File
	done     <-chan error
	stderr   *limitedBuffer
}

func runPipeline(ctx context.Context, tools video.Tools, input, output string, gt gyroTimeline, cfg Config) (Report, error) {
	ctx, stop := context.WithTimeout(ctx, cfg.Timeout)
	defer stop()
	// The stages and this function cancel for a failure of their own, and say so
	// with the cause, so pipelineError can tell that from the caller's cancel or
	// the timeout and report what the tools said.
	ctx, fail := context.WithCancelCause(ctx)
	defer fail(nil)
	cancel := context.CancelFunc(func() { fail(errStageFailed) })
	started := time.Now()
	p, err := preparePipeline(ctx, tools, input, gt, cfg)
	if err != nil {
		return Report{}, err
	}
	tmp, err := createTempOutputPath(output, ".tmp.mp4")
	if err != nil {
		return Report{}, err
	}
	defer func() { _ = os.Remove(tmp) }()
	dec, err := startToolPipe(ctx, tools.FFmpeg, buildDecodeArgs(input, clipRange{cfg.StartS, cfg.DurationS}), false)
	if err != nil {
		return Report{}, err
	}
	defer func() { _ = dec.endpoint.Close() }()
	enc, err := startToolPipe(ctx, tools.FFmpeg, encodeArgs(p.meta, input, clipRange{cfg.StartS, cfg.DurationS}, cfg.Encoder, tmp), true)
	if err != nil {
		cancel()
		return Report{}, errors.Join(err, <-dec.done)
	}
	defer func() { _ = enc.endpoint.Close() }()
	writer, read, written, mono := p.execute(ctx, cancel, dec.endpoint, enc.endpoint)
	decErr, encErr := <-dec.done, <-enc.done
	if err := pipelineError(ctx, read, written, dec, enc, decErr, encErr); err != nil {
		return Report{}, err
	}
	info, err := os.Stat(tmp)
	if err != nil {
		return Report{}, err
	}
	if err := atomicReplaceFile(tmp, output); err != nil {
		return Report{}, err
	}
	return p.report(input, output, writer, written.n, mono, info.Size(), time.Since(started)), nil
}

func preparePipeline(ctx context.Context, tools video.Tools, input string, gt gyroTimeline, cfg Config) (*pipeline, error) {
	meta, err := probeVideo(ctx, tools.FFprobe, input)
	if err != nil {
		return nil, err
	}
	spec, err := grade.Lookup(cfg.Grade)
	if err != nil {
		return nil, err
	}
	lut, err := spec.Compile()
	if err != nil {
		return nil, err
	}
	p := &pipeline{meta: meta, cfg: cfg, gt: gt, grade: lut, geom: newGridGeometry(meta, cfg.Grid)}
	if cfg.OSDRestore {
		p.osd, err = buildStationaryOSDMap(ctx, tools.FFmpeg, input, meta, clipRange{cfg.StartS, cfg.DurationS}, max(1, osdGrid(cfg.Grid)))
		if err != nil {
			return nil, fmt.Errorf("build OSD map: %w", err)
		}
	}
	p.preSem, p.jobSem = make(chan struct{}, max(4, cfg.Workers*2)), make(chan struct{}, max(4, cfg.Workers*2))
	p.pool.New = func() any {
		return &outBuf{Y: make([]byte, meta.N), Cb: make([]byte, meta.CN), Cr: make([]byte, meta.CN),
			RawLuma: make([]float32, cfg.Grid*cfg.Grid), RawChroma: make([]float32, cfg.Grid*cfg.Grid)}
	}
	return p, nil
}

func osdGrid(grid int) int {
	if grid == 0 {
		return 64
	}
	return grid
}

// Explicit pipes let RunTool supervise Start and Wait without racing Cmd's pipe
// handles. The callback stages can stream concurrently with that supervision.
func startToolPipe(ctx context.Context, executable string, args []string, input bool) (toolPipe, error) {
	read, write, err := os.Pipe()
	if err != nil {
		return toolPipe{}, err
	}
	cmd := exec.Command(executable, args...) //nolint:gosec // The machine config selects ffmpeg; arguments are passed without a shell.
	endpoint, child := read, write
	if input {
		endpoint, child = write, read
		cmd.Stdin = child
	} else {
		cmd.Stdout = child
	}
	stderr := newLimitedBuffer(64 * 1024)
	cmd.Stderr = stderr
	done := make(chan error, 1)
	go func() { err := jobs.RunTool(ctx, cmd); done <- errors.Join(err, child.Close()) }()
	return toolPipe{endpoint, done, stderr}, nil
}

func encodeArgs(meta videoMeta, input string, r clipRange, encoder, output string) []string {
	args := []string{"-nostdin", "-v", "error", "-y", "-f", "rawvideo", "-pix_fmt", "yuv420p", "-s", fmt.Sprintf("%dx%d", meta.W, meta.H), "-r", meta.FPSRational, "-i", "-"}
	// Second input carries the source clip's optional audio track, matching remux.
	if r.StartS > 0 {
		args = append(args, "-ss", fmt.Sprintf("%.4f", r.StartS))
	}
	if r.DurationS > 0 {
		args = append(args, "-t", fmt.Sprintf("%.4f", r.DurationS))
	}
	args = append(args, "-i", input, "-map", "0:v:0", "-map", "1:a:0?")
	if encoder == "nvenc" {
		args = append(args, "-c:v", "h264_nvenc", "-preset", "p4", "-cq", "18")
	} else {
		args = append(args, "-c:v", "libx264", "-crf", "16", "-preset", "fast")
	}
	return append(args, "-c:a", "aac", "-b:a", "96k", "-pix_fmt", "yuv420p", "-movflags", "+faststart", output)
}

// errStageFailed is the cause of a cancel that a stage made after its own
// failure, as opposed to one from the caller or the timeout.
var errStageFailed = errors.New("a pipeline stage failed")

func pipelineError(ctx context.Context, read, written stageResult, dec, enc toolPipe, decErr, encErr error) error {
	if read.err != nil {
		return fmt.Errorf("%w (decode stderr: %s)", read.err, dec.stderr.String())
	}
	if ctx.Err() != nil && !errors.Is(context.Cause(ctx), errStageFailed) {
		return errors.Join(ctx.Err(), written.err, decErr, encErr)
	}
	if errors.Is(context.Cause(ctx), errStageFailed) {
		// The failure stopped both tools, so each of their errors may be a
		// result of that. All are reported, the encoder first, because the
		// encoder's reason is what a broken pipe hides.
		var errs []error
		if written.err != nil {
			errs = append(errs, fmt.Errorf("encode pipe: %w: %s", written.err, enc.stderr.String()))
		}
		if encErr != nil {
			errs = append(errs, fmt.Errorf("ffmpeg encode: %w: %s", encErr, enc.stderr.String()))
		}
		if decErr != nil {
			errs = append(errs, fmt.Errorf("ffmpeg decode: %w: %s", decErr, dec.stderr.String()))
		}
		if len(errs) == 0 {
			return ctx.Err()
		}
		return errors.Join(errs...)
	}
	if decErr != nil {
		return fmt.Errorf("ffmpeg decode: %w: %s", decErr, dec.stderr.String())
	}
	if written.err != nil {
		return fmt.Errorf("encode pipe: %w: %s", written.err, enc.stderr.String())
	}
	if encErr != nil {
		return fmt.Errorf("ffmpeg encode: %w: %s", encErr, enc.stderr.String())
	}
	if read.n == 0 || read.n != written.n {
		return fmt.Errorf("frame count mismatch: read %d, wrote %d", read.n, written.n)
	}
	return nil
}

func (p *pipeline) report(input, output string, w *frameWriter, n, mono int, bytes int64, elapsed time.Duration) Report {
	var cells, static int
	if p.osd != nil {
		cells, static = p.osd.CellCount, p.osd.StaticCnt
	}
	var luma, chroma, throughput float64
	if w.blender.frames > 0 {
		luma = math.Round(w.blender.sumLumaClean/float64(w.blender.frames)*1000) / 10
		chroma = math.Round(w.blender.sumChromaClean/float64(w.blender.frames)*1000) / 10
	}
	if elapsed.Seconds() > 0 {
		throughput = math.Round(float64(n)/elapsed.Seconds()*10) / 10
	}
	return Report{Input: input, Output: output, Width: p.meta.W, Height: p.meta.H, FPS: p.meta.FPS, Mode: p.cfg.Mode,
		Grid: p.cfg.Grid, Grade: p.grade.Spec.ID, Encoder: p.cfg.Encoder, Workers: p.cfg.Workers, GyroSpans: len(p.gt.Spans),
		Frames: n, MonoFrames: mono, GyroActiveFrames: p.gyroActive.Load(), RainbowRows: p.healed.Load(), OSDCells: cells,
		OSDStaticCells: static, OSDRestoredCells: w.osd.osdRestoredCells, AvgLumaCleanedPct: luma,
		AvgChromaCleanedPct: chroma, ElapsedMs: elapsed.Milliseconds(), ThroughputFPS: throughput, OutputBytes: bytes}
}
