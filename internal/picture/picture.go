// Package picture measures unscaled 8-bit yuv420p planes without I/O or state.
package picture

import (
	"errors"
	"math"
)

// Version changes whenever the measured values or their trace encoding change.
const Version = "4"

// Frame contains tightly packed full-size planes. Chroma dimensions round up.
// Measure borrows the slices and never modifies them.
type Frame struct {
	Width, Height int
	Y, Cb, Cr     []byte
}

// Stats holds raw code-value measurements. DiffPrev is nil on the first frame.
// Sat and HF retain clean-proto's float32 arithmetic and sampling exactly.
// ChromaBurst and RowShift are filled separately from borrowed previous planes.
type Stats struct {
	LumaMean     float64  `json:"luma_mean"`
	LumaSD       float64  `json:"luma_sd"`
	Sat          float32  `json:"sat"`
	HF           float32  `json:"hf"`
	Mono         bool     `json:"mono"`
	HFExc        float64  `json:"hf_exc"`
	ChromaHF     float64  `json:"chroma_hf"`
	RowJit       float64  `json:"rowjit"`
	DiffPrev     *float64 `json:"diff_prev"`
	BandRowJit   float64  `json:"band_rowjit"`
	BandChromaHF float64  `json:"band_chroma_hf"`
	ChromaBurst  *float64 `json:"chroma_burst"`
	RowShift     *float64 `json:"row_shift"`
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
	regionalLo := min(48, f.Height)
	s.BandRowJit, s.BandChromaHF = regional(f, regionalLo, hi)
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

// regional takes independent maxima over 16-luma-row windows, overlapping by
// eight rows inside [48,330), clamped to the frame. The final full window
// anchors at the lower boundary. Short frames can have a shorter window.
func regional(f Frame, lo, hi int) (row, chromaHF float64) {
	cw := (f.Width + 1) / 2
	for start := lo; start < hi; start += 8 {
		y := min(start, max(lo, hi-16))
		end := min(y+16, hi)
		row = max(row, rowJitter(f.Y, f.Width, y, end))
		chromaHF = max(chromaHF, (horizontal(f.Cb, cw, y/2, end/2)+horizontal(f.Cr, cw, y/2, end/2))/2)
		if end == hi {
			break
		}
	}
	return
}

func rowJitter(p []byte, width, lo, hi int) float64 {
	return rowDifference(p, width, lo, hi, 1) - 0.5*rowDifference(p, width, lo, hi, 2)
}

// ChromaBurst measures row-local colour change in excess of co-located luma
// motion. The result is the maximum row median inside the maximum-chroma-HF
// window minus the median across all measured rows, clamped at zero. Equal-HF
// ties choose greater row change. Chroma changes average both planes and luma
// averages the corresponding 2x2 pixels. Nil previous planes give nil.
func ChromaBurst(f Frame, previousY, previousCb, previousCr []byte) (*float64, error) {
	if err := f.validate(previousY); err != nil {
		return nil, err
	}
	if previousY == nil && previousCb == nil && previousCr == nil {
		return nil, nil
	}
	if len(previousY) != len(f.Y) || len(previousCb) != len(f.Cb) || len(previousCr) != len(f.Cr) {
		return nil, errors.New("previous picture plane length differs from dimensions")
	}
	cw := (f.Width + 1) / 2
	lo, hi := min(48, f.Height)/2, min(330, f.Height)/2
	var rows [2041]int
	rowCount := 0
	var rowChanges [165]int
	for y := lo; y < hi; y++ {
		var pixels [1021]int
		for x := range cw {
			i := y*cw + x
			n := abs(int(f.Cb[i])-int(previousCb[i])) + abs(int(f.Cr[i])-int(previousCr[i]))
			luma, cellPixels := 0, 0
			for yy := 2 * y; yy < min(2*y+2, f.Height); yy++ {
				for xx := 2 * x; xx < min(2*x+2, f.Width); xx++ {
					j := yy*f.Width + xx
					luma += abs(int(f.Y[j]) - int(previousY[j]))
					cellPixels++
				}
			}
			// Both changes are in quarter-code units. Chroma averages two
			// planes, while luma averages the corresponding 2x2 block.
			pixels[max(0, 2*n-luma*(4/cellPixels))]++
		}
		n := histogramMiddle(pixels[:], cw)
		rows[n]++
		rowCount++
		rowChanges[y] = n
	}
	peak, bestHF := 0, -1.0
	regionalLo, regionalHi := min(48, f.Height), min(330, f.Height)
	for start := regionalLo; start < regionalHi; start += 8 {
		y := min(start, max(regionalLo, regionalHi-16))
		end := min(y+16, regionalHi)
		hf := (horizontal(f.Cb, cw, y/2, end/2) + horizontal(f.Cr, cw, y/2, end/2)) / 2
		local := 0
		for row := y / 2; row < end/2; row++ {
			local = max(local, rowChanges[row])
		}
		if hf > bestHF {
			bestHF, peak = hf, local
		} else if hf == bestHF {
			peak = max(peak, local)
		}
		if end == regionalHi {
			break
		}
	}
	value := 0.0
	if rowCount > 0 {
		value = max(0, float64(2*peak-histogramMiddle(rows[:], rowCount))/16)
	}
	return &value, nil
}

// histogramMiddle returns the sum of the two central bins. Duplicating the
// middle value for odd sizes keeps caller-scaled medians exact.
func histogramMiddle(histogram []int, count int) int {
	total, lower := 0, -1
	for n, c := range histogram {
		total += c
		if lower < 0 && total > (count-1)/2 {
			lower = n
		}
		if total > count/2 {
			return lower + n
		}
	}
	return 0
}
