package video

import (
	"errors"
	"fmt"
	"math"
	"strconv"

	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

// Column names of a series in its trace file.
const (
	colTime     = "time_us"
	colDX       = "dx"
	colDY       = "dy"
	colRoll     = "roll"
	colQuality  = "quality"
	colContrast = "contrast"
)

// Series is how the camera moved over a clip: one sample for each pair of
// consecutive frames. Sample k is the motion from frame k to frame k+1, so it
// covers the clip from Time[k] for one frame. It is a value; the alignment reads
// it and never the pictures.
type Series struct {
	Info Info
	// Width and Height are the size the pictures were measured at.
	Width, Height int
	// Frames is how many pictures the clip gave. There is one sample fewer.
	Frames int
	// Notes say what a reader of the series must know, such as a check that could
	// not be made.
	Notes []string
	// Time is the clip time, in microseconds, of the frame each sample starts at.
	Time []int64
	// DX, DY, Roll and Quality are as in Motion.
	DX, DY, Roll, Quality, Contrast []float64
}

func newSeries(info Info, w, h int) Series { return Series{Info: info, Width: w, Height: h} }

func (s *Series) add(m Motion) {
	k := int64(len(s.Time))
	s.Time = append(s.Time, k*1_000_000*int64(s.Info.FPSDen)/int64(s.Info.FPSNum))
	s.DX = append(s.DX, m.DX)
	s.DY = append(s.DY, m.DY)
	s.Roll = append(s.Roll, m.Roll)
	s.Quality = append(s.Quality, m.Quality)
	s.Contrast = append(s.Contrast, m.Contrast)
}

// Len is the number of samples.
func (s Series) Len() int { return len(s.Time) }

// FPS is the clip's frame rate.
func (s Series) FPS() float64 { return s.Info.FPS() }

// DurationS is the length of the clip in seconds.
func (s Series) DurationS() float64 { return float64(s.Frames) / s.FPS() }

// Decimals of each column in the trace file: a hundred-thousandth of a pixel and
// of a radian, a thousandth of the peak height and a hundredth of a grey level.
const (
	motionDecimals   = 5
	qualityDecimals  = 3
	contrastDecimals = 2
)

// File is the series as a trace file of kind video, with one log, which is how
// it is cached.
func (s Series) File() traces.File {
	enc := func(v []float64, dec int) []int64 {
		out := make([]int64, len(v))
		scale := math.Pow10(dec)
		for i, x := range v {
			if math.IsNaN(x) || math.IsInf(x, 0) {
				continue // a sample that is not a number has no reading, and is zero
			}
			out[i] = int64(math.Round(x * scale))
		}
		return out
	}
	info := map[string]string{
		"fps":      fmt.Sprintf("%d/%d", s.Info.FPSNum, s.Info.FPSDen),
		"width":    strconv.Itoa(s.Info.Width),
		"height":   strconv.Itoa(s.Info.Height),
		"analysis": fmt.Sprintf("%dx%d", s.Width, s.Height),
		"frames":   strconv.Itoa(s.Frames),
	}
	l := traces.Log{
		Index: 1, Notes: s.Notes, Rows: s.Len(), DurationUs: int64(s.Frames) * 1_000_000 * int64(s.Info.FPSDen) / int64(s.Info.FPSNum), Info: info,
		Columns: []traces.Column{
			{Name: colTime, Unit: "us", Type: traces.I64, Data: s.Time},
			{Name: colDX, Unit: "px", Type: traces.I32, Decimals: motionDecimals, Data: enc(s.DX, motionDecimals)},
			{Name: colDY, Unit: "px", Type: traces.I32, Decimals: motionDecimals, Data: enc(s.DY, motionDecimals)},
			{Name: colRoll, Unit: "rad", Type: traces.I32, Decimals: motionDecimals, Data: enc(s.Roll, motionDecimals)},
			{Name: colQuality, Type: traces.I32, Decimals: qualityDecimals, Data: enc(s.Quality, qualityDecimals)},
			{Name: colContrast, Unit: "grey", Type: traces.I32, Decimals: contrastDecimals, Data: enc(s.Contrast, contrastDecimals)},
		},
	}
	return traces.File{Schema: traces.Schema, Kind: traces.KindVideo, Logs: []traces.Log{l}}
}

// FromFile reads a series back from the trace file File makes.
func FromFile(f traces.File) (Series, error) {
	if f.Kind != traces.KindVideo || len(f.Logs) != 1 {
		return Series{}, errors.New("not the trace file of one clip's camera motion")
	}
	l := f.Logs[0]
	s := Series{Notes: l.Notes}
	fps := l.Info["fps"]
	if _, err := fmt.Sscanf(fps, "%d/%d", &s.Info.FPSNum, &s.Info.FPSDen); err != nil || s.Info.FPSNum <= 0 || s.Info.FPSDen <= 0 {
		return Series{}, fmt.Errorf("the frame rate %q is not readable", fps)
	}
	var err error
	if s.Info.Width, err = strconv.Atoi(l.Info["width"]); err != nil {
		return Series{}, fmt.Errorf("width: %w", err)
	}
	if s.Info.Height, err = strconv.Atoi(l.Info["height"]); err != nil {
		return Series{}, fmt.Errorf("height: %w", err)
	}
	if _, err := fmt.Sscanf(l.Info["analysis"], "%dx%d", &s.Width, &s.Height); err != nil {
		return Series{}, fmt.Errorf("analysis size: %w", err)
	}
	if s.Frames, err = strconv.Atoi(l.Info["frames"]); err != nil {
		return Series{}, fmt.Errorf("frames: %w", err)
	}
	col := func(name string) (traces.Column, error) {
		c, ok := l.Column(name)
		if !ok {
			return c, fmt.Errorf("no %s column", name)
		}
		return c, nil
	}
	t, err := col(colTime)
	if err != nil {
		return Series{}, err
	}
	s.Time = t.Data
	for _, c := range []struct {
		name string
		dst  *[]float64
	}{{colDX, &s.DX}, {colDY, &s.DY}, {colRoll, &s.Roll}, {colQuality, &s.Quality}, {colContrast, &s.Contrast}} {
		col, err := col(c.name)
		if err != nil {
			return Series{}, err
		}
		scale := math.Pow10(col.Decimals)
		*c.dst = make([]float64, len(col.Data))
		for i, v := range col.Data {
			(*c.dst)[i] = float64(v) / scale
		}
	}
	return s, nil
}
