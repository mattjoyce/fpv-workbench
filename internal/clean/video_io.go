package clean

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	"github.com/mattjoyce/fpv-workbench/internal/video"
)

// clipRange models the active temporal window of a source video.
type clipRange struct {
	StartS    float64
	DurationS float64 // 0 means until end of file
}

func (r clipRange) effectiveBounds(totalDur float64) (start, end float64) {
	start = r.StartS
	if start < 0 {
		start = 0
	}
	if totalDur > 0 && start > totalDur {
		start = totalDur
	}
	if r.DurationS > 0 {
		end = start + r.DurationS
		if totalDur > 0 && end > totalDur {
			end = totalDur
		}
	} else {
		end = totalDur
	}
	if end < start {
		end = start
	}
	return start, end
}

// limitedBuffer keeps at most maxBytes of tail output so noisy ffmpeg stderr cannot OOM.
type limitedBuffer struct {
	max int
	buf []byte
}

func newLimitedBuffer(maxBytes int) *limitedBuffer {
	if maxBytes <= 0 {
		maxBytes = 64 * 1024
	}
	return &limitedBuffer{max: maxBytes}
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if n >= b.max {
		b.buf = append(b.buf[:0], p[n-b.max:]...)
		return n, nil
	}
	overflow := len(b.buf) + n - b.max
	if overflow > 0 {
		copy(b.buf, b.buf[overflow:])
		b.buf = b.buf[:len(b.buf)-overflow]
	}
	b.buf = append(b.buf, p...)
	return n, nil
}

func (b *limitedBuffer) String() string {
	return strings.TrimSpace(string(b.buf))
}

// probeVideo runs a single timeout-bounded ffprobe JSON call and validates all geometry/FPS invariants.
func probeVideo(ctx context.Context, ffprobe, path string) (videoMeta, error) {
	pctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	cmd := exec.Command(ffprobe, "-v", "error", //nolint:gosec // The machine config selects ffprobe; the input is read only.
		"-select_streams", "v:0",
		"-show_entries", "stream=width,height,r_frame_rate,avg_frame_rate,nb_frames,duration:format=duration",
		"-of", "json", path)
	var out bytes.Buffer
	errBuf := newLimitedBuffer(16 * 1024)
	cmd.Stdout = &out
	cmd.Stderr = errBuf
	if err := jobs.RunTool(pctx, cmd); err != nil {
		return videoMeta{}, fmt.Errorf("ffprobe %s: %w: %s", path, err, errBuf.String())
	}

	var parsed struct {
		Streams []struct {
			Width      int    `json:"width"`
			Height     int    `json:"height"`
			RFrameRate string `json:"r_frame_rate"`
			AvgRate    string `json:"avg_frame_rate"`
			Frames     string `json:"nb_frames"`
			Duration   string `json:"duration"`
		} `json:"streams"`
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
		return videoMeta{}, fmt.Errorf("ffprobe json parse %s: %w", path, err)
	}
	if len(parsed.Streams) == 0 {
		return videoMeta{}, fmt.Errorf("ffprobe %s: no video stream found", path)
	}
	st := parsed.Streams[0]
	w, h := st.Width, st.Height
	if w > 4096 || h > 4096 || w < 32 || h < 32 || (w&1) != 0 || (h&1) != 0 {
		return videoMeta{}, fmt.Errorf("ffprobe %s: invalid video dimensions %dx%d (must be even and >=32x32)", path, w, h)
	}
	fpsStr := strings.TrimSpace(st.RFrameRate)
	fps, err := steadyFPS(fpsStr, st.AvgRate, st.Frames, st.Duration)
	if err != nil {
		return videoMeta{}, fmt.Errorf("ffprobe %s: %w", path, err)
	}
	var dur float64
	for _, ds := range []string{parsed.Format.Duration, st.Duration} {
		if d, err := strconv.ParseFloat(strings.TrimSpace(ds), 64); err == nil && d > 0 && !math.IsInf(d, 0) && !math.IsNaN(d) {
			dur = d
			break
		}
	}
	if dur <= 0 {
		return videoMeta{}, fmt.Errorf("ffprobe %s: missing or invalid duration (format=%q stream=%q)", path, parsed.Format.Duration, st.Duration)
	}
	cw, ch := w/2, h/2
	return videoMeta{
		W: w, H: h, CW: cw, CH: ch,
		N: w * h, CN: cw * ch,
		FPS: fps, FPSRational: fpsStr,
		Duration: dur,
	}, nil
}

func parseRationalFPS(s string) (float64, error) {
	if s == "" {
		return 0, fmt.Errorf("empty frame rate")
	}
	if num, den, ok := strings.Cut(s, "/"); ok {
		nf, e1 := strconv.ParseFloat(strings.TrimSpace(num), 64)
		df, e2 := strconv.ParseFloat(strings.TrimSpace(den), 64)
		if e1 != nil || e2 != nil || df <= 0 || nf <= 0 || math.IsNaN(nf) || math.IsNaN(df) || math.IsInf(nf, 0) || math.IsInf(df, 0) {
			return 0, fmt.Errorf("invalid rational frame rate %q", s)
		}
		fps := nf / df
		if fps < 1.0 || fps > 1000.0 {
			return 0, fmt.Errorf("frame rate %.3f out of range [1, 1000] from %q", fps, s)
		}
		return fps, nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f < 1.0 || f > 1000.0 || math.IsNaN(f) {
		return 0, fmt.Errorf("invalid frame rate %q", s)
	}
	return f, nil
}

// steadyFPS reads the base frame rate and refuses a variable-rate clip.
func steadyFPS(base, avg, frames, duration string) (float64, error) {
	fps, err := parseRationalFPS(base)
	if err != nil {
		return 0, err
	}
	if fillsDuration(fps, frames, duration) {
		return fps, nil
	}
	return fps, constantRate(base, avg)
}

// fillsDuration reports whether the frame count at the base rate gives the
// stream's duration to the millisecond. The remuxed MP4 keeps its duration in
// whole milliseconds, so its average rate is a hair off the base (60.0001 for
// 60) though no frame is missing. A missing frame is out by a whole frame. Like
// the exact rate check, it sees only totals, so gaps that cancel out pass.
func fillsDuration(fps float64, frames, duration string) bool {
	n, err := strconv.ParseInt(strings.TrimSpace(frames), 10, 64)
	if err != nil || n <= 0 {
		return false
	}
	d, err := strconv.ParseFloat(strings.TrimSpace(duration), 64)
	if err != nil || d <= 0 {
		return false
	}
	return math.Abs(float64(n)/fps-d) <= min(0.001, 0.25/fps)
}

// constantRate refuses a clip whose base and average frame rates differ, as
// internal/video does. The decode passes frames through at their own timing,
// so a variable-rate clip would put every frame after a gap early on the gyro
// clock and come out short when encoded at a constant rate.
func constantRate(base, avg string) error {
	bn, bd, bok := strings.Cut(strings.TrimSpace(base), "/")
	an, ad, aok := strings.Cut(strings.TrimSpace(avg), "/")
	if bok && aok {
		x, e1 := strconv.ParseInt(bn, 10, 64)
		y, e2 := strconv.ParseInt(bd, 10, 64)
		u, e3 := strconv.ParseInt(an, 10, 64)
		v, e4 := strconv.ParseInt(ad, 10, 64)
		if e1 == nil && e2 == nil && e3 == nil && e4 == nil && y > 0 && v > 0 && u > 0 && x*v == u*y {
			return nil
		}
	}
	return fmt.Errorf("%w: it is %s as the stream's base and %s on average", video.ErrVariableRate, base, avg)
}

// buildDecodeArgs constructs accurate ffmpeg decode arguments for a clipRange.
func buildDecodeArgs(inPath string, r clipRange) []string {
	args := []string{"-nostdin", "-v", "error", "-flags", "+bitexact"}
	if r.StartS > 0 {
		preSeek := r.StartS - 2.0
		postSeek := 2.0
		if preSeek < 0 {
			preSeek = 0
			postSeek = r.StartS
		}
		if preSeek > 0 {
			args = append(args, "-ss", fmt.Sprintf("%.4f", preSeek))
		}
		args = append(args, "-i", inPath, "-ss", fmt.Sprintf("%.4f", postSeek))
	} else {
		args = append(args, "-i", inPath)
	}
	if r.DurationS > 0 {
		args = append(args, "-t", fmt.Sprintf("%.4f", r.DurationS))
	}
	args = append(args, "-map", "0:v:0", "-an", "-sn", "-dn", "-sws_flags", "accurate_rnd+bitexact+full_chroma_int", "-fps_mode", "passthrough", "-f", "rawvideo", "-pix_fmt", "yuv420p", "-")
	return args
}

// grabYUVFrame decodes a single raw YUV420p frame at timestamp t with a bounded timeout.
func grabYUVFrame(ctx context.Context, ffmpeg, inPath string, t float64, m videoMeta) (y, cb, cr []uint8, err error) {
	fctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	args := buildDecodeArgs(inPath, clipRange{StartS: t})
	args = append(args[:len(args)-1], "-frames:v", "1", "pipe:1")
	cmd := exec.Command(ffmpeg, args...) //nolint:gosec // The machine config selects ffmpeg; the input is read only.

	var out bytes.Buffer
	errBuf := newLimitedBuffer(16 * 1024)
	cmd.Stdout = &out
	cmd.Stderr = errBuf
	if err := jobs.RunTool(fctx, cmd); err != nil {
		return nil, nil, nil, fmt.Errorf("ffmpeg grab @%.3fs: %w: %s", t, err, errBuf.String())
	}
	raw := out.Bytes()
	want := m.N + 2*m.CN
	if len(raw) < want {
		return nil, nil, nil, fmt.Errorf("ffmpeg grab @%.3fs: short frame (%d < %d bytes)", t, len(raw), want)
	}
	y = make([]uint8, m.N)
	cb = make([]uint8, m.CN)
	cr = make([]uint8, m.CN)
	copy(y, raw[:m.N])
	copy(cb, raw[m.N:m.N+m.CN])
	copy(cr, raw[m.N+m.CN:m.N+2*m.CN])
	return y, cb, cr, nil
}

// writeFileAtomic writes data to a unique temp file in the destination directory and swaps safely.
func writeFileAtomic(dstPath string, data []byte) error {
	dir := filepath.Dir(dstPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(dstPath)+".*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := atomicReplaceFile(tmpName, dstPath); err != nil {
		return err
	}
	ok = true
	return nil
}

// atomicReplaceFile publishes only a completed output. Rename-over-existing is
// atomic on the supported local Unix filesystems; failure leaves the old file.
func atomicReplaceFile(tmpPath, outPath string) error {
	return os.Rename(tmpPath, outPath)
}

// createTempOutputPath allocates a collision-free temporary file path in outPath's directory.
func createTempOutputPath(outPath, suffix string) (string, error) {
	dir := filepath.Dir(outPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, "."+filepath.Base(outPath)+".*"+suffix)
	if err != nil {
		return "", err
	}
	name := f.Name()
	if err := f.Close(); err != nil {
		return "", errors.Join(err, os.Remove(name))
	}
	return name, nil
}

var _ io.Writer = (*limitedBuffer)(nil)
