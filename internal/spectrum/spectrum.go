// Package spectrum measures a recording's sound once and keeps it as a value.
// The value is the log magnitude of the omni channel of an A-format recording
// (the sum of its four capsules), frame by frame, from 0 to 4 kHz, quantised to
// half a decibel in one byte. It is the raw spectrum, not whitened, so the fit
// that reads it can change without the recording being read off the share
// again. It knows nothing of the craft.
//
// The format is `workbench.spectrum/1`, described in docs/ARCHITECTURE.md under
// "Contracts". A file is gzip. Its first line is one JSON header, and the rest
// is Frames rows of Bins bytes, frame by frame, with no padding. Frame j covers
// the recording's samples from j*Hop to j*Hop+Window, so its centre is
// (j*Hop+Window/2)/SampleRate seconds after the recording's first sample. A byte
// b stands for FloorDB+b*StepDB decibels of magnitude, for a sample at full
// scale of 1, so 0 is 70 dB below one and 255 is 57.5 above. A quieter or louder
// bin is held at the end. A sound of full scale on all four capsules is 78 dB
// and the digital floor of a 24-bit recorder is far below -70, and the sound of
// a park on a quiet day, in the field, sits at -30 to -50, so the range holds
// what there is to be heard.
package spectrum

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"

	"github.com/mattjoyce/fpv-workbench/internal/dsp"
	"github.com/mattjoyce/fpv-workbench/internal/wav"
)

// Schema names this format. A change a reader must know about gets a new number.
const Schema = "workbench.spectrum/1"

// The transform's shape. Changing any of them changes what the bytes mean, so
// it is a new job version in extract.
const (
	// Window is the transform's length in samples, 5.9 Hz a bin at 48 kHz.
	Window = 8192
	// Hop is the step between frames in samples, 25 ms at 48 kHz.
	Hop = 1200
	// MaxHz is the highest frequency kept.
	MaxHz = 4000
	// StepDB is the size of a byte's step in decibels, and FloorDB the level of
	// byte 0.
	StepDB  = 0.5
	FloorDB = -70.0
	// chunkFrames is how many sample frames are read at once.
	chunkFrames = 48000
)

// Source names what the spectrum is of.
const Source = "omni sum of the four capsules FLU, FRD, BLD and BRU"

// maxFrames bounds what a reader will allocate: 12 hours at 40 frames a second.
const maxFrames = 12 * 3600 * 40

// Header is the first line of a file.
type Header struct {
	Schema     string  `json:"schema"`
	Source     string  `json:"source"`
	SampleRate int     `json:"sample_rate"`
	Window     int     `json:"window"`
	Hop        int     `json:"hop"`
	Bins       int     `json:"bins"`
	Frames     int     `json:"frames"`
	BinHz      float64 `json:"bin_hz"`
	StepDB     float64 `json:"step_db"`
	FloorDB    float64 `json:"floor_db"`
	// Recording is what the file said of itself: format, length, the recorder's
	// own date and time reference, the track names, the mic position.
	Recording wav.Info `json:"recording"`
	Notes     []string `json:"notes,omitempty"`
}

// File is a header and the bytes it describes.
type File struct {
	Header
	// Data is Frames rows of Bins bytes.
	Data []byte `json:"-"`
}

// Frame is row j of the spectrum.
func (f File) Frame(j int) []byte { return f.Data[j*f.Bins : (j+1)*f.Bins] }

// FrameTime is the centre of frame j in seconds after the recording's first
// sample.
func (h Header) FrameTime(j int) float64 {
	return (float64(j)*float64(h.Hop) + float64(h.Window)/2) / float64(h.SampleRate)
}

// StepS is the time between frames in seconds.
func (h Header) StepS() float64 { return float64(h.Hop) / float64(h.SampleRate) }

// DurationS is the recording's length in seconds.
func (h Header) DurationS() float64 { return h.Recording.DurationS() }

// Level is the magnitude a byte stands for, in decibels.
func (h Header) Level(b byte) float64 { return h.FloorDB + float64(b)*h.StepDB }

// Stats says what Compute did, for a test or a report.
type Stats struct {
	// BytesRead is what Compute took from the stream.
	BytesRead int64
	// PeakBufferedBytes is the most it held of the recording at once. It does
	// not depend on the recording's length.
	PeakBufferedBytes int
}

// binsFor is how many bins reach MaxHz.
func binsFor(rate int) int { return int(float64(MaxHz)*float64(Window)/float64(rate)) + 1 }

// framesFor is how many whole windows a recording of n frames holds at this hop.
func framesFor(n int64) int {
	if n < Window {
		return 0
	}
	return int((n-Window)/Hop) + 1
}

// ErrLayout means the recording is not an A-format one, whose capsules sum to
// the omni channel.
var ErrLayout = errors.New("not an A-format recording")

// Compute reads a WAV from r once, in order, and writes its spectrum to w. size
// is the length of the whole stream, which a data size that runs past it is
// clamped to. It holds one second of samples and one row of the spectrum, so
// its memory does not depend on the recording's length. It stops reading when
// the last whole window is done, so a caller that hashes the stream must read
// the rest itself.
func Compute(ctx context.Context, r io.Reader, size int64, w io.Writer) (Header, Stats, error) {
	var stats Stats
	cr := &countingReader{r: r, n: &stats.BytesRead}
	info, err := wav.ReadHeader(cr, size)
	if err != nil {
		return Header{}, stats, err
	}
	if !info.IsAFormat() {
		return Header{}, stats, fmt.Errorf("%w: the file has %d channels named %v", ErrLayout, info.Channels, info.TrackNames)
	}
	h := Header{
		Schema: Schema, Source: Source, SampleRate: info.SampleRate, Window: Window, Hop: Hop,
		Bins: binsFor(info.SampleRate), Frames: framesFor(info.Frames), BinHz: float64(info.SampleRate) / Window,
		StepDB: StepDB, FloorDB: FloorDB, Recording: info, Notes: info.Notes,
	}
	if h.Frames > maxFrames {
		return Header{}, stats, fmt.Errorf("the recording is %d frames long, more than the %d a spectrum holds", h.Frames, maxFrames)
	}
	line, err := json.Marshal(h)
	if err != nil {
		return Header{}, stats, err
	}
	zw, err := gzip.NewWriterLevel(w, gzip.DefaultCompression)
	if err != nil {
		return Header{}, stats, err
	}
	bw := bufio.NewWriterSize(zw, 1<<16)
	_, _ = bw.Write(line)
	_ = bw.WriteByte('\n')
	if err := transform(ctx, cr, info, h, bw, &stats); err != nil {
		return Header{}, stats, err
	}
	return h, stats, errors.Join(bw.Flush(), zw.Close())
}

type countingReader struct {
	r io.Reader
	n *int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	*c.n += int64(n)
	return n, err
}

// transform reads the samples and writes each frame as it is complete. The
// signal buffer holds the samples from the start of the next frame, which is
// never more than a window and a chunk.
func transform(ctx context.Context, r io.Reader, info wav.Info, h Header, w io.Writer, stats *Stats) error {
	plan, err := dsp.NewPlan(Window)
	if err != nil {
		return err
	}
	win := hann(Window)
	x := make([]complex128, Window)
	row := make([]byte, h.Bins)
	raw := make([]byte, chunkFrames*info.BlockAlign)
	sig := make([]float64, 0, Window+chunkFrames)
	sums := make([]float64, chunkFrames)
	remaining, written := info.Frames, 0
	for remaining > 0 && written < h.Frames {
		if err := ctx.Err(); err != nil {
			return err
		}
		n := int(min(remaining, chunkFrames))
		if _, err := io.ReadFull(r, raw[:n*info.BlockAlign]); err != nil {
			return fmt.Errorf("reading the samples after %d frames: %w", info.Frames-remaining, err)
		}
		remaining -= int64(n)
		got := wav.SumFrames(raw[:n*info.BlockAlign], info.Channels, info.BitsPerSample, sums[:n])
		sig = append(sig, sums[:got]...)
		stats.PeakBufferedBytes = max(stats.PeakBufferedBytes, len(raw)+8*cap(sig)+8*len(sums)+16*len(x))
		pos := 0
		for len(sig)-pos >= Window && written < h.Frames {
			for i := range x {
				x[i] = complex(float64(sig[pos+i]*win[i]), 0)
			}
			plan.Transform(x, false)
			for k := range row {
				row[k] = quantise(magnitudeDB(x[k]))
			}
			if _, err := w.Write(row); err != nil {
				return err
			}
			written++
			pos += Hop
		}
		sig = append(sig[:0], sig[min(pos, len(sig)):]...)
	}
	if written != h.Frames {
		return fmt.Errorf("the recording ended after %d of %d frames", written, h.Frames)
	}
	return nil
}

// magnitudeDB is 20 log10 of a bin's magnitude, with every product rounded
// before the add so that arm64 and amd64 give the same bits.
func magnitudeDB(c complex128) float64 {
	re, im := real(c), imag(c)
	p := float64(re*re) + float64(im*im)
	return 10 * math.Log10(max(p, 1e-24))
}

func quantise(db float64) byte {
	q := math.Floor((db-FloorDB)/StepDB + 0.5)
	return byte(min(max(q, 0), 255))
}

func hann(n int) []float64 {
	w := make([]float64, n)
	for i := range w {
		w[i] = 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/float64(n-1))
	}
	return w
}

// ReadHeader decodes the header only, which is all a report needs.
func ReadHeader(r io.Reader) (Header, error) {
	_, h, err := readHeader(r)
	return h, err
}

func readHeader(r io.Reader) (*bufio.Reader, Header, error) {
	zr, err := gzip.NewReader(r)
	if err != nil {
		return nil, Header{}, err
	}
	br := bufio.NewReaderSize(zr, 1<<16)
	line, err := br.ReadBytes('\n')
	if err != nil {
		return nil, Header{}, fmt.Errorf("spectrum header: %w", err)
	}
	var h Header
	if err := json.NewDecoder(bytes.NewReader(line)).Decode(&h); err != nil {
		return nil, Header{}, fmt.Errorf("spectrum header: %w", err)
	}
	switch {
	case h.Schema != Schema:
		return nil, Header{}, fmt.Errorf("unsupported spectrum schema %q", h.Schema)
	case h.Frames < 0 || h.Frames > maxFrames || h.Bins <= 0 || h.Bins > Window/2+1 || h.SampleRate <= 0 || h.Hop <= 0 || h.Window <= 0:
		return nil, Header{}, fmt.Errorf("spectrum header: %d frames of %d bins", h.Frames, h.Bins)
	}
	return br, h, nil
}

// Read decodes a whole file.
func Read(r io.Reader) (File, error) {
	br, h, err := readHeader(r)
	if err != nil {
		return File{}, err
	}
	f := File{Header: h, Data: make([]byte, h.Frames*h.Bins)}
	if _, err := io.ReadFull(br, f.Data); err != nil {
		return File{}, fmt.Errorf("spectrum data: %w", err)
	}
	// The gzip trailer is checked as the stream ends, so a damaged one shows
	// here as an error that is not about extra bytes.
	switch _, err := br.ReadByte(); {
	case err == nil:
		return File{}, errors.New("trailing bytes after the last frame")
	case !errors.Is(err, io.EOF):
		return File{}, fmt.Errorf("spectrum trailer: %w", err)
	}
	return f, nil
}
