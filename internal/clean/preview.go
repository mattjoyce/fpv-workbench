package clean

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"os"
	"sync"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/grade"
	"github.com/mattjoyce/fpv-workbench/internal/video"
)

// PreviewCache memoizes video metadata and stationary OSD maps across Studio
// preview tweaks on the same clip so slider adjustments skip repeated ffprobe
// and 28-frame OSD sampling.
type PreviewCache struct {
	mu   sync.Mutex
	meta map[metaCacheKey]videoMeta
	osd  map[osdCacheKey]*osdMap
}

type metaCacheKey struct {
	path    string
	size    int64
	mtimeNS int64
}

type osdCacheKey struct {
	meta metaCacheKey
	grid int
}

// NewPreviewCache creates an empty bounded preview cache.
func NewPreviewCache() *PreviewCache {
	return &PreviewCache{
		meta: map[metaCacheKey]videoMeta{},
		osd:  map[osdCacheKey]*osdMap{},
	}
}

func (c *PreviewCache) statKey(path string) (metaCacheKey, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return metaCacheKey{}, false
	}
	return metaCacheKey{path: path, size: info.Size(), mtimeNS: info.ModTime().UnixNano()}, true
}

func (c *PreviewCache) getMeta(ctx context.Context, ffprobe, path string) (videoMeta, metaCacheKey, error) {
	if c == nil {
		m, err := probeVideo(ctx, ffprobe, path)
		return m, metaCacheKey{}, err
	}
	k, ok := c.statKey(path)
	if ok {
		c.mu.Lock()
		if m, hit := c.meta[k]; hit {
			c.mu.Unlock()
			return m, k, nil
		}
		c.mu.Unlock()
	}
	m, err := probeVideo(ctx, ffprobe, path)
	if err != nil {
		return videoMeta{}, metaCacheKey{}, err
	}
	if ok {
		c.mu.Lock()
		if len(c.meta) >= 32 {
			clear(c.meta)
		}
		c.meta[k] = m
		c.mu.Unlock()
	}
	return m, k, nil
}

func (c *PreviewCache) getOSD(ctx context.Context, ffmpeg, path string, m videoMeta, mk metaCacheKey, grid int) (*osdMap, error) {
	grid = max(1, osdGrid(grid))
	if c != nil && mk.path != "" {
		okKey := osdCacheKey{meta: mk, grid: grid}
		c.mu.Lock()
		if cached, hit := c.osd[okKey]; hit {
			c.mu.Unlock()
			return cached, nil
		}
		c.mu.Unlock()
		built, err := buildStationaryOSDMap(ctx, ffmpeg, path, m, clipRange{}, grid)
		if err != nil {
			return nil, err
		}
		c.mu.Lock()
		if len(c.osd) >= 16 {
			clear(c.osd)
		}
		c.osd[okKey] = built
		c.mu.Unlock()
		return built, nil
	}
	return buildStationaryOSDMap(ctx, ffmpeg, path, m, clipRange{}, grid)
}

// FramePreview holds pixel-aligned before/after JPEG frames and cleaner stats
// produced by running the exact Go cleaner pipeline up to TimestampS.
type FramePreview struct {
	Width          int
	Height         int
	DurationS      float64
	TimestampS     float64
	Frames         int
	OSDCells       int
	OSDStaticCells int
	RainbowRows    int64
	ElapsedMs      int64
	BeforeJPEG     []byte
	AfterJPEG      []byte
}

// PreviewFrame runs the exact Go cleaner + OSD restore + grade LUT over a short
// warm-up window ending at tS and returns pixel-aligned before and after JPEGs.
// It never writes to cache or takes heavy.lock.
func PreviewFrame(ctx context.Context, tools video.Tools, input string, tS float64, gyro []GyroSpan, cfg Config, cache *PreviewCache) (FramePreview, error) {
	if input == "" {
		return FramePreview{}, errors.New("preview requires input path")
	}
	if err := cfg.Validate(); err != nil {
		return FramePreview{}, err
	}
	started := time.Now()
	meta, mk, err := cache.getMeta(ctx, tools.FFprobe, input)
	if err != nil {
		return FramePreview{}, err
	}
	tS, startS, durS := previewWindow(meta, tS, cfg.Mode)

	cfg.StartS = startS
	cfg.DurationS = durS
	if cfg.Timeout <= 0 || cfg.Timeout > 45*time.Second {
		cfg.Timeout = 45 * time.Second
	}
	ctx, stop := context.WithTimeout(ctx, cfg.Timeout)
	defer stop()
	p, err := preparePreviewPipeline(ctx, tools, input, meta, mk, gyro, cfg, cache)
	if err != nil {
		return FramePreview{}, err
	}
	beforeRaw, afterRaw, frames, err := capturePreviewFrames(ctx, tools.FFmpeg, input, meta, clipRange{startS, durS}, p)
	if err != nil {
		return FramePreview{}, err
	}
	beforeJPG, afterJPG, err := encodePreviewPair(beforeRaw, afterRaw, meta)
	if err != nil {
		return FramePreview{}, err
	}
	var osdCells, osdStatic int
	if p.osd != nil {
		osdCells, osdStatic = p.osd.CellCount, p.osd.StaticCnt
	}
	return FramePreview{
		Width:          meta.W,
		Height:         meta.H,
		DurationS:      meta.Duration,
		TimestampS:     tS,
		Frames:         frames,
		OSDCells:       osdCells,
		OSDStaticCells: osdStatic,
		RainbowRows:    p.healed.Load(),
		ElapsedMs:      time.Since(started).Milliseconds(),
		BeforeJPEG:     beforeJPG,
		AfterJPEG:      afterJPG,
	}, nil
}

func capturePreviewFrames(ctx context.Context, ffmpegPath, input string, meta videoMeta, span clipRange, p *pipeline) ([]byte, []byte, int, error) {
	ctx, fail := context.WithCancelCause(ctx)
	defer fail(nil)
	cancel := context.CancelFunc(func() { fail(errStageFailed) })

	dec, err := startToolPipe(ctx, ffmpegPath, buildDecodeArgs(input, span), false)
	if err != nil {
		return nil, nil, 0, err
	}
	defer func() { _ = dec.endpoint.Close() }()

	frameBytes := meta.N + 2*meta.CN
	beforeCap := newLastFrameCapture(frameBytes)
	afterCap := newLastFrameCapture(frameBytes)
	tee := io.TeeReader(dec.endpoint, beforeCap)

	_, readRes, writtenRes, _ := p.execute(ctx, cancel, tee, afterCap)
	decErr := <-dec.done
	if err := previewError(ctx, readRes, writtenRes, dec, decErr); err != nil {
		return nil, nil, 0, err
	}
	if !beforeCap.hasFrame || !afterCap.hasFrame {
		return nil, nil, 0, errors.New("no frame decoded at requested timestamp")
	}
	return beforeCap.last, afterCap.last, writtenRes.n, nil
}

// PreviewClip renders a short bounded MP4 preview into output using the exact
// cleaner pipeline and optional PreviewCache.
func PreviewClip(ctx context.Context, tools video.Tools, input, output string, gyro []GyroSpan, cfg Config, cache *PreviewCache) (Report, error) {
	if input == "" || output == "" {
		return Report{}, errors.New("preview clip requires input and output paths")
	}
	if err := cfg.Validate(); err != nil {
		return Report{}, err
	}
	if cfg.Timeout <= 0 || cfg.Timeout > 2*time.Minute {
		cfg.Timeout = 2 * time.Minute
	}
	ctx, stop := context.WithTimeout(ctx, cfg.Timeout)
	defer stop()
	ctx, fail := context.WithCancelCause(ctx)
	defer fail(nil)
	cancel := context.CancelFunc(func() { fail(errStageFailed) })
	started := time.Now()

	meta, mk, err := cache.getMeta(ctx, tools.FFprobe, input)
	if err != nil {
		return Report{}, err
	}
	p, err := preparePreviewPipeline(ctx, tools, input, meta, mk, gyro, cfg, cache)
	if err != nil {
		return Report{}, err
	}
	tmp, err := createTempOutputPath(output, ".tmp.mp4")
	if err != nil {
		return Report{}, err
	}
	defer func() { _ = os.Remove(tmp) }()

	r := clipRange{cfg.StartS, cfg.DurationS}
	dec, err := startToolPipe(ctx, tools.FFmpeg, buildDecodeArgs(input, r), false)
	if err != nil {
		return Report{}, err
	}
	defer func() { _ = dec.endpoint.Close() }()
	enc, err := startToolPipe(ctx, tools.FFmpeg, encodeArgs(p.meta, input, r, cfg.Encoder, tmp), true)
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

func preparePreviewPipeline(ctx context.Context, tools video.Tools, input string, meta videoMeta, mk metaCacheKey, gyro []GyroSpan, cfg Config, cache *PreviewCache) (*pipeline, error) {
	spec, err := grade.Lookup(cfg.Grade)
	if err != nil {
		return nil, err
	}
	lut, err := spec.Compile()
	if err != nil {
		return nil, err
	}
	gt := gyroTimeline{Spans: make([]gyroSpan, len(gyro))}
	for i, sp := range gyro {
		gt.Spans[i] = sp.inner
	}
	p := &pipeline{meta: meta, cfg: cfg, gt: gt, grade: lut, geom: newGridGeometry(meta, cfg.Grid)}
	if cfg.OSDRestore {
		p.osd, err = cache.getOSD(ctx, tools.FFmpeg, input, meta, mk, cfg.Grid)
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

func previewError(ctx context.Context, read, written stageResult, dec toolPipe, decErr error) error {
	if read.err != nil {
		return fmt.Errorf("%w (decode stderr: %s)", read.err, dec.stderr.String())
	}
	if ctx.Err() != nil && !errors.Is(context.Cause(ctx), errStageFailed) {
		return errors.Join(ctx.Err(), written.err, decErr)
	}
	if decErr != nil {
		return fmt.Errorf("ffmpeg decode: %w: %s", decErr, dec.stderr.String())
	}
	if written.err != nil {
		return fmt.Errorf("preview capture: %w", written.err)
	}
	if read.n == 0 || read.n != written.n {
		return fmt.Errorf("frame count mismatch: read %d, wrote %d", read.n, written.n)
	}
	return nil
}

// lastFrameCapture implements io.WriteCloser and retains only the most recent
// complete frameBytes-sized raw YUV420p frame written to it.
type lastFrameCapture struct {
	frameSize int
	cur       []byte
	curLen    int
	last      []byte
	hasFrame  bool
}

func newLastFrameCapture(frameSize int) *lastFrameCapture {
	return &lastFrameCapture{
		frameSize: frameSize,
		cur:       make([]byte, frameSize),
		last:      make([]byte, frameSize),
	}
}

func (c *lastFrameCapture) Write(p []byte) (int, error) {
	total := len(p)
	for len(p) > 0 {
		n := copy(c.cur[c.curLen:], p)
		c.curLen += n
		p = p[n:]
		if c.curLen == c.frameSize {
			copy(c.last, c.cur)
			c.hasFrame = true
			c.curLen = 0
		}
	}
	return total, nil
}

// Close implements io.WriteCloser.
func (c *lastFrameCapture) Close() error { return nil }

func previewWindow(meta videoMeta, tS float64, mode string) (clampedT, startS, durS float64) {
	if tS < 0 {
		tS = 0
	}
	if meta.Duration > 0.05 && tS > meta.Duration-0.05 {
		tS = meta.Duration - 0.05
	}
	warmup := 0.55
	if mode == "stageA" {
		warmup = 0.05
	}
	startS = max(0, tS-warmup)
	frameStep := 1.0 / max(1.0, meta.FPS)
	durS = max(2*frameStep, (tS-startS)+1.5*frameStep)
	return tS, startS, durS
}

func encodePreviewPair(before, after []byte, meta videoMeta) ([]byte, []byte, error) {
	beforeJPG, err := encodeYUV420JPEG(before, meta, 94)
	if err != nil {
		return nil, nil, fmt.Errorf("encode before frame: %w", err)
	}
	afterJPG, err := encodeYUV420JPEG(after, meta, 94)
	if err != nil {
		return nil, nil, fmt.Errorf("encode after frame: %w", err)
	}
	return beforeJPG, afterJPG, nil
}

func encodeYUV420JPEG(raw []byte, m videoMeta, quality int) ([]byte, error) {
	if len(raw) < m.N+2*m.CN {
		return nil, fmt.Errorf("short YUV420 frame: %d < %d", len(raw), m.N+2*m.CN)
	}
	img := &image.YCbCr{
		Y:              raw[:m.N],
		Cb:             raw[m.N : m.N+m.CN],
		Cr:             raw[m.N+m.CN : m.N+2*m.CN],
		YStride:        m.W,
		CStride:        m.CW,
		SubsampleRatio: image.YCbCrSubsampleRatio420,
		Rect:           image.Rect(0, 0, m.W, m.H),
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
