package picture

import "slices"

// RowShift measures new horizontal row displacement in luma code values.
// Rows [48,330) use 128-pixel windows overlapping by 64, with the last window
// anchored at the right edge. Every window has a 16-pixel margin and samples
// every second pixel. Widths below 34 have no usable stencil.
//
// A row's best horizontal shift against its predecessor must explain over half
// their disagreement. It must also equal the difference of their shifts into
// the previous frame, whose residuals must each explain over half that spatial
// disagreement. Previous spatial evidence and the segment's median spatial
// evidence across rows are subtracted before taking the maximum. This rejects
// persistent edges, distributed shear and edges whose rows move together.
// Nil previous is Missing. Inputs are borrowed and never mutated.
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
		matches := make([]rowMatch, hi-lo-1)
		gains := make([]float64, len(matches))
		count := float64((right - left - 32 + 1) / 2)
		for y := lo + 1; y < hi; y++ {
			m := matchRows(f.Y[(y-1)*f.Width:y*f.Width], f.Y[y*f.Width:(y+1)*f.Width], left, right, true)
			matches[y-lo-1] = m
			gains[y-lo-1] = float64(m.gain()) / count
		}
		sorted := slices.Clone(gains)
		slices.Sort(sorted)
		n := len(sorted)
		background := (sorted[(n-1)/2] + sorted[n/2]) / 2
		for i, gain := range gains {
			if gain-background <= value {
				continue
			}
			y, spatial := lo+1+i, matches[i]
			above := matchRows(previous[(y-1)*f.Width:y*f.Width], f.Y[(y-1)*f.Width:y*f.Width], left, right, false)
			row := matchRows(previous[y*f.Width:(y+1)*f.Width], f.Y[y*f.Width:(y+1)*f.Width], left, right, false)
			if row.shift-above.shift != spatial.shift {
				continue
			}
			temporal := float64(max(0, spatial.zero-2*max(above.best, row.best))) / count
			if temporal <= value {
				continue
			}
			old := matchRows(previous[(y-1)*f.Width:y*f.Width], previous[y*f.Width:(y+1)*f.Width], left, right, true)
			value = max(value, min(temporal, gain-float64(old.gain())/count-background))
		}
		if right == f.Width {
			break
		}
	}
	return &value, nil
}

type rowMatch struct{ shift, zero, best int }

func (m rowMatch) gain() int { return max(0, m.zero-2*m.best) }

// majorityOnly can stop candidates at half the original cost because weaker
// matches have zero gain. Temporal matching needs the actual minimum instead.
func matchRows(above, row []byte, left, right int, majorityOnly bool) rowMatch {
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
	m := rowMatch{zero: cost(0, 1<<30)}
	m.best = m.zero
	if majorityOnly {
		m.best = (m.zero + 1) / 2
	}
	for distance := 1; distance <= 16 && m.best > 0; distance++ {
		for _, shift := range []int{-distance, distance} {
			if c := cost(shift, m.best); c < m.best {
				m.best, m.shift = c, shift
			}
		}
	}
	return m
}
