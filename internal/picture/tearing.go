package picture

import "slices"

// RowShift measures newly appearing horizontal row displacement in luma code
// values. Rows [48,330) use 128-pixel windows overlapping by 64, with the last
// window anchored at the right edge. Every window has a 16-pixel margin and
// samples every second pixel. Widths below 34 have no usable stencil.
//
// Each row is aligned to its predecessor over integer shifts [-16,16]. Gain
// is max(0, unshifted SAD minus twice minimum SAD), requiring alignment to
// explain a majority of disagreement. Subtracting the previous gain at the
// same location and the segment's median gain rejects persistent edges and
// distributed shear. The maximum residual is returned. Nil previous is Missing.
// Inputs are borrowed and never mutated.
func RowShift(f Frame, previous []byte) (*float64, error) {
	if err := f.validate(previous); err != nil {
		return nil, err
	}
	if previous == nil {
		return nil, nil
	}
	value := 0.0
	lo, hi := min(48, f.Height), min(330, f.Height)
	if f.Width < 34 || hi-lo < 2 {
		return &value, nil
	}
	for start := 0; start < f.Width; start += 64 {
		left := min(start, max(0, f.Width-128))
		right := min(left+128, f.Width)
		current := make([]float64, hi-lo-1)
		for y := lo + 1; y < hi; y++ {
			current[y-lo-1] = alignmentGain(f.Y[(y-1)*f.Width:y*f.Width], f.Y[y*f.Width:(y+1)*f.Width], left, right)
		}
		sorted := slices.Clone(current)
		slices.Sort(sorted)
		n := len(sorted)
		background := (sorted[(n-1)/2] + sorted[n/2]) / 2
		for i, gain := range current {
			// Previous evidence is nonnegative, so only a current gain
			// that can beat the maximum needs its previous alignment.
			if gain-background > value {
				y := lo + 1 + i
				old := alignmentGain(previous[(y-1)*f.Width:y*f.Width], previous[y*f.Width:(y+1)*f.Width], left, right)
				value = max(value, gain-old-background)
			}
		}
		if right == f.Width {
			break
		}
	}
	return &value, nil
}

func alignmentGain(above, row []byte, left, right int) float64 {
	cost := func(shift, stop int) int {
		sum := 0
		for x := left + 16; x < right-16; x += 2 {
			sum += abs(int(row[x]) - int(above[x+shift]))
			if sum >= stop {
				return sum
			}
		}
		return sum
	}
	zero := cost(0, 1<<30)
	// Candidates that cannot explain half the zero-shift cost are irrelevant.
	best := (zero + 1) / 2
	for distance := 1; distance <= 16 && best > 0; distance++ {
		best = min(best, cost(-distance, best), cost(distance, best))
	}
	count := (right - left - 32 + 1) / 2
	return float64(max(0, zero-2*best)) / float64(count)
}
