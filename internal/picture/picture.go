// Package picture measures unscaled 8-bit yuv420p planes without I/O or state.
package picture

import (
	"errors"
	"math"
)

// Version changes whenever the measured values or their trace encoding change.
const Version = "2"

// Frame contains tightly packed full-size planes. Chroma dimensions round up.
// Measure borrows the slices and never modifies them.
type Frame struct {
	Width, Height int
	Y, Cb, Cr     []byte
}

// Stats holds raw code-value measurements. DiffPrev is nil on the first frame.
// Sat and HF retain clean-proto's float32 arithmetic and sampling exactly.
type Stats struct {
	LumaMean      float64  `json:"luma_mean"`
	LumaSD        float64  `json:"luma_sd"`
	Sat           float32  `json:"sat"`
	HF            float32  `json:"hf"`
	Mono          bool     `json:"mono"`
	HFExc         float64  `json:"hf_exc"`
	ChromaHF      float64  `json:"chroma_hf"`
	RowJit        float64  `json:"rowjit"`
	DiffPrev      *float64 `json:"diff_prev"`
	BandRowJit    float64  `json:"band_rowjit"`
	BandChromaHF  float64  `json:"band_chroma_hf"`
	BandChromaJit float64  `json:"band_chroma_jit"`
}

// Measure measures one frame. A nil previous plane means frame zero; otherwise
// previous must be a full-size luma plane. Luma mean, population SD and change
// use every luma pixel. HFExc uses every interior pixel without an OSD mask.
// ChromaHF and RowJit use the Python reference's fixed [70,330) luma row band,
// clamped to the frame height. An empty stencil gives zero.
func Measure(f Frame, previous []byte) (Stats, error) {
	if err := f.validate(previous); err != nil {
		return Stats{}, err
	}
	var s Stats
	var sum, squares, change float64
	for i, b := range f.Y {
		v := float64(b)
		sum += v
		squares += v * v
		if previous != nil {
			change += float64(abs(int(b) - int(previous[i])))
		}
	}
	n := float64(len(f.Y))
	s.LumaMean = sum / n
	s.LumaSD = math.Sqrt(max(0, squares/n-s.LumaMean*s.LumaMean))
	if previous != nil {
		d := change / n
		s.DiffPrev = &d
	}
	s.Sat, s.HF = canonical(f)
	s.Mono = s.Sat < 5
	s.HFExc = excess(f)
	lo, hi := min(70, f.Height), min(330, f.Height)
	cw := (f.Width + 1) / 2
	s.ChromaHF = (horizontal(f.Cb, cw, lo/2, hi/2) + horizontal(f.Cr, cw, lo/2, hi/2)) / 2
	s.RowJit = rowJitter(f.Y, f.Width, lo, hi)
	s.BandRowJit, s.BandChromaHF, s.BandChromaJit = regional(f, lo, hi)
	return s, nil
}

func (f Frame) validate(previous []byte) error {
	// Bound multiplication and allocation in callers, including malformed sizes.
	if f.Width <= 0 || f.Height <= 0 || f.Width > 1<<16 || f.Height > 1<<16 || int64(f.Width)*int64(f.Height) > 1<<28 {
		return errors.New("invalid picture dimensions")
	}
	cw, ch := (f.Width+1)/2, (f.Height+1)/2
	if len(f.Y) != f.Width*f.Height || len(f.Cb) != cw*ch || len(f.Cr) != cw*ch || previous != nil && len(previous) != len(f.Y) {
		return errors.New("picture plane length differs from dimensions")
	}
	return nil
}

// canonical ports osd.go measureFrameStats literally, including integer bands,
// two-pixel strides, edge exclusion, L1 chroma norm and half second difference.
func canonical(f Frame) (sat, hf float32) {
	w, h, cw, ch := f.Width, f.Height, (f.Width+1)/2, (f.Height+1)/2
	var sum, count int
	for y := ch / 10; y < ch*5/6; y += 2 {
		for x := 4; x < cw-4; x += 2 {
			i := y*cw + x
			sum += abs(int(f.Cb[i])-128) + abs(int(f.Cr[i])-128)
			count++
		}
	}
	if count > 0 {
		sat = float32(sum) / float32(count)
	}
	sum, count = 0, 0
	for y := h / 10; y < h*5/6; y += 2 {
		for x := 8; x < w-8; x += 2 {
			i := y*w + x
			sum += abs(2*int(f.Y[i]) - int(f.Y[i-1]) - int(f.Y[i+1]))
			count++
		}
	}
	if count > 0 {
		hf = 0.5 * float32(sum) / float32(count)
	}
	return sat, hf
}

func excess(f Frame) float64 {
	var sum float64
	var count int
	for y := 1; y < f.Height-1; y++ {
		for x := 1; x < f.Width-1; x++ {
			i := y*f.Width + x
			hfx := float64(abs(2*int(f.Y[i])-int(f.Y[i-1])-int(f.Y[i+1]))) * 0.5
			hfy := float64(abs(2*int(f.Y[i])-int(f.Y[i-f.Width])-int(f.Y[i+f.Width]))) * 0.5
			sum += max(0, hfx-2*hfy)
			count++
		}
	}
	if count == 0 {
		return 0
	}
	return sum / float64(count)
}

func horizontal(p []byte, width, lo, hi int) float64 {
	var sum, count int64
	for y := lo; y < hi; y++ {
		for x := 1; x < width-1; x++ {
			i := y*width + x
			sum += int64(abs(int(p[i-1]) - 2*int(p[i]) + int(p[i+1])))
			count++
		}
	}
	if count == 0 {
		return 0
	}
	return float64(sum) / float64(count)
}

func rowDifference(p []byte, width, lo, hi, step int) float64 {
	var sum, count int64
	for y := lo + step; y < hi; y++ {
		for x := 0; x < width; x++ {
			sum += int64(abs(int(p[y*width+x]) - int(p[(y-step)*width+x])))
			count++
		}
	}
	if count == 0 {
		return 0
	}
	return float64(sum) / float64(count)
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// regional takes the maximum over 16-luma-row windows, overlapping by eight
// rows inside [70,330), clamped to the frame. The final window is anchored
// at the lower boundary, so only frames with fewer than 16 band rows shorten it.
// Row jitter is adjacent-row absolute difference minus half the two-row
// difference. Chroma uses both planes at their native half resolution.
// Maxima are independent and need not belong to the same window.
func regional(f Frame, lo, hi int) (row, chromaHF, chromaJit float64) {
	cw := (f.Width + 1) / 2
	for start := lo; start < hi; start += 8 {
		y := min(start, max(lo, hi-16))
		end := min(y+16, hi)
		row = max(row, rowJitter(f.Y, f.Width, y, end))
		chromaHF = max(chromaHF, (horizontal(f.Cb, cw, y/2, end/2)+horizontal(f.Cr, cw, y/2, end/2))/2)
		chromaJit = max(chromaJit, (rowJitter(f.Cb, cw, y/2, end/2)+rowJitter(f.Cr, cw, y/2, end/2))/2)
		if end == hi {
			break
		}
	}
	return
}

func rowJitter(p []byte, width, lo, hi int) float64 {
	return rowDifference(p, width, lo, hi, 1) - 0.5*rowDifference(p, width, lo, hi, 2)
}
