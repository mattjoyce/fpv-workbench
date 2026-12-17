package video

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os/exec"
	"strconv"
	"strings"

	"github.com/mattjoyce/fpv-workbench/internal/jobs"
)

// AnalysisWidth is the width, in pixels, the pictures are shrunk to before their
// motion is measured. Shrinking hard is what keeps a clip's cost in time, and
// the sub-pixel shift of a patch is still good to a few hundredths of a pixel.
const AnalysisWidth = 160

// maxProbe bounds what is read from a probe's output.
const maxProbe = 1 << 20

// Tools names the programs a measurement runs. A name without a directory is
// looked up on PATH.
type Tools struct {
	FFmpeg, FFprobe string
}

// Info is what the container says about a clip's picture.
type Info struct {
	Width, Height int
	// FPSNum and FPSDen are the frame rate as a fraction, such as 60 and 1.
	FPSNum, FPSDen int
	// Frames is the number of pictures the container counts, or 0 when it does not say.
	Frames int
}

// FPS is the frame rate in frames a second.
func (i Info) FPS() float64 { return float64(i.FPSNum) / float64(i.FPSDen) }

// ErrVariableRate means a clip's frames are not at an even spacing, so a frame's
// place in the clip is not its number over the rate. The measurement does not
// handle that yet, and says so instead of reading a wrong time from it.
var ErrVariableRate = errors.New("the clip's frame rate is not constant")

// Probe asks ffprobe about the first picture stream of a clip. It runs as a
// supervised tool, so a stuck probe is killed with the job that runs it.
func Probe(ctx context.Context, ffprobe, path string) (Info, error) {
	var out, errb capped
	out.max, errb.max = maxProbe, 4096
	cmd := exec.Command(ffprobe, "-v", "error", "-select_streams", "v:0", //nolint:gosec,nolintlint // The machine config names ffprobe.
		"-show_entries", "stream=width,height,r_frame_rate,avg_frame_rate,nb_frames", "-of", "json", path)
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := jobs.RunTool(ctx, cmd); err != nil {
		if ctx.Err() != nil {
			return Info{}, fmt.Errorf("ffprobe stopped: %w", ctx.Err())
		}
		return Info{}, fmt.Errorf("ffprobe failed: %w: %s", err, errb.String())
	}
	return parseProbe(out.b)
}

func parseProbe(b []byte) (Info, error) {
	var doc struct {
		Streams []struct {
			Width    int    `json:"width"`
			Height   int    `json:"height"`
			RFrame   string `json:"r_frame_rate"`
			AvgFrame string `json:"avg_frame_rate"`
			NbFrames string `json:"nb_frames"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return Info{}, fmt.Errorf("ffprobe output: %w", err)
	}
	if len(doc.Streams) == 0 {
		return Info{}, errors.New("the file has no picture stream")
	}
	s := doc.Streams[0]
	rn, rd, rok := fraction(s.RFrame)
	an, ad, aok := fraction(s.AvgFrame)
	switch {
	case !rok || !aok:
		return Info{}, fmt.Errorf("the frame rate %q, %q is not readable", s.RFrame, s.AvgFrame)
	case rn*ad != an*rd:
		return Info{}, fmt.Errorf("%w: it is %s as the stream's base and %s on average", ErrVariableRate, s.RFrame, s.AvgFrame)
	case s.Width <= 0 || s.Height <= 0:
		return Info{}, errors.New("the picture has no size")
	}
	n, _ := strconv.Atoi(s.NbFrames)
	return Info{Width: s.Width, Height: s.Height, FPSNum: rn, FPSDen: rd, Frames: max(n, 0)}, nil
}

// fraction reads "60/1" or "30000/1001".
func fraction(s string) (num, den int, ok bool) {
	a, b, found := strings.Cut(s, "/")
	if !found {
		return 0, 0, false
	}
	n, err1 := strconv.Atoi(a)
	d, err2 := strconv.Atoi(b)
	return n, d, err1 == nil && err2 == nil && n > 0 && d > 0
}

// AnalysisSize is the size the pictures of a clip are shrunk to: the analysis
// width, and the height in proportion, made even.
func AnalysisSize(w, h int) (aw, ah int) {
	aw = AnalysisWidth
	ah = int(math.Round(float64(aw)*float64(h)/float64(w)/2)) * 2
	return aw, ah
}

// Measure streams a clip through ffmpeg and returns how the camera moved. The
// pictures come through a pipe as small grey frames, one at a time, so memory is
// two frames and a few spectra however long the clip is. ffmpeg runs under
// jobs.RunTool, in its own process group, and is killed with the context.
func Measure(ctx context.Context, tools Tools, path string) (Series, error) {
	info, err := Probe(ctx, tools.FFprobe, path)
	if err != nil {
		return Series{}, err
	}
	aw, ah := AnalysisSize(info.Width, info.Height)
	est, ok := NewEstimator(aw, ah)
	if !ok {
		return Series{}, fmt.Errorf("the picture, %dx%d, is too small to measure", info.Width, info.Height)
	}
	s := newSeries(info, aw, ah)
	err = stream(ctx, tools.FFmpeg, path, aw, ah, func(frame []byte) {
		if m, ok := est.Push(frame); ok {
			s.add(m)
		}
		s.Frames++
	})
	if err != nil {
		return Series{}, err
	}
	if info.Frames == 0 {
		s.Notes = append(s.Notes, "the container does not count its frames, so the number of pictures ffmpeg gave was not checked against it")
	}
	if info.Frames > 0 && s.Frames != info.Frames {
		return Series{}, fmt.Errorf("ffmpeg gave %d pictures and the container counts %d, so the clip is damaged or cut short", s.Frames, info.Frames)
	}
	if s.Frames < 2 {
		return Series{}, errors.New("the clip has fewer than two pictures")
	}
	return s, nil
}

// stream runs ffmpeg on a clip and calls each with every frame, as aw*ah grey
// values the callee must not keep.
func stream(ctx context.Context, ffmpeg, path string, aw, ah int, each func([]byte)) error {
	cmd := exec.Command(ffmpeg, "-nostdin", "-v", "error", "-flags", "+bitexact", "-i", path, "-map", "0:v:0", "-an", "-sn", "-dn", //nolint:gosec,nolintlint // The machine config names ffmpeg.
		"-vf", fmt.Sprintf("scale=%d:%d:flags=area+accurate_rnd+bitexact+full_chroma_int,format=gray", aw, ah),
		"-fps_mode", "passthrough", "-f", "rawvideo", "-pix_fmt", "gray", "pipe:1")
	return pipeFrames(ctx, cmd, aw*ah, each)
}

func pipeFrames(ctx context.Context, cmd *exec.Cmd, size int, each func([]byte)) error {
	pr, pw := io.Pipe()
	var errb capped
	errb.max = 4096
	cmd.Stdout, cmd.Stderr = pw, &errb
	ran := make(chan error, 1)
	go func() {
		err := jobs.RunTool(ctx, cmd)
		// The reader sees the tool's own error as its end, or end of file when
		// there is none. RunTool has returned, so every byte the tool wrote has
		// been handed to the pipe.
		_ = pw.CloseWithError(err)
		ran <- err
	}()
	// The only way reading fails is the tool ending badly or a frame cut short,
	// so the tool's error, when there is one, is the cause.
	readErr := readFrames(pr, size, each)
	if readErr != nil {
		_ = pr.CloseWithError(readErr)
	}
	runErr := <-ran
	switch {
	case runErr != nil && ctx.Err() != nil:
		return fmt.Errorf("ffmpeg stopped: %w", ctx.Err())
	case runErr != nil:
		return fmt.Errorf("ffmpeg failed: %w: %s", runErr, errb.String())
	case readErr != nil:
		return fmt.Errorf("reading the frames: %w", readErr)
	}
	return nil
}

// readFrames reads whole frames until the stream ends. A stream that ends in
// the middle of a frame is an error.
func readFrames(r io.Reader, size int, each func([]byte)) error {
	br := bufio.NewReaderSize(r, 1<<20)
	buf := make([]byte, size)
	for {
		_, err := io.ReadFull(br, buf)
		switch {
		case err == nil:
			each(buf)
		case errors.Is(err, io.EOF):
			return nil
		default:
			return err
		}
	}
}

// capped keeps the first max bytes written to it and drops the rest, so a tool
// that talks without end cannot grow a buffer.
type capped struct {
	b   []byte
	max int
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.max - len(c.b); room > 0 {
		c.b = append(c.b, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

func (c *capped) String() string { return strings.TrimSpace(string(bytes.ToValidUTF8(c.b, nil))) }
