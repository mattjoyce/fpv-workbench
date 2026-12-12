// Package dsp holds the small signal-processing pieces the video work needs: a
// fast Fourier transform and the correlations built on it. It is pure
// arithmetic on slices and holds no state beyond precomputed tables.
package dsp

import (
	"math"
	"math/bits"
)

// Plan holds the tables for transforms of one power-of-two length. A plan is
// read-only once made, so goroutines may share one.
type Plan struct {
	n    int
	rev  []int
	root []complex128 // root[k] = exp(-2 pi i k / n), k < n/2
}

// NewPlan makes a plan for length n, which must be a power of two. It panics
// otherwise: that is a mistake in the caller, and no input can cause it.
func NewPlan(n int) *Plan {
	if n < 1 || n&(n-1) != 0 {
		panic("dsp: transform length must be a power of two")
	}
	p := &Plan{n: n, rev: make([]int, n), root: make([]complex128, n/2)}
	shift := bits.UintSize - bits.Len(uint(n-1))
	if n == 1 {
		shift = bits.UintSize
	}
	for i := range p.rev {
		if n > 1 {
			p.rev[i] = int(bits.Reverse(uint(i)) >> shift)
		}
	}
	for k := range p.root {
		s, c := math.Sincos(-2 * math.Pi * float64(k) / float64(n))
		p.root[k] = complex(c, s)
	}
	return p
}

// Len is the length the plan transforms.
func (p *Plan) Len() int { return p.n }

// Transform replaces x with its discrete Fourier transform, or with the
// inverse transform, scaled by 1/n, when inverse is set. x must have the plan's
// length.
func (p *Plan) Transform(x []complex128, inverse bool) {
	n := p.n
	for i, j := range p.rev {
		if i < j {
			x[i], x[j] = x[j], x[i]
		}
	}
	for size := 2; size <= n; size <<= 1 {
		half, step := size/2, n/size
		for start := 0; start < n; start += size {
			for k := 0; k < half; k++ {
				w := p.root[k*step]
				if inverse {
					w = complex(real(w), -imag(w))
				}
				a, b := x[start+k], x[start+k+half]*w
				x[start+k], x[start+k+half] = a+b, a-b
			}
		}
	}
	if inverse {
		s := complex(1/float64(n), 0)
		for i := range x {
			x[i] *= s
		}
	}
}

// Plan2D transforms row-major images of rows by cols, both powers of two.
type Plan2D struct {
	rows, cols int
	pr, pc     *Plan
	col        []complex128
}

// NewPlan2D makes a plan for images of the given size. A Plan2D keeps a scratch
// column, so one plan must not be used by two goroutines at once.
func NewPlan2D(rows, cols int) *Plan2D {
	return &Plan2D{rows: rows, cols: cols, pr: NewPlan(cols), pc: NewPlan(rows), col: make([]complex128, rows)}
}

// Transform replaces img, of rows*cols values, with its 2D transform or inverse.
func (p *Plan2D) Transform(img []complex128, inverse bool) {
	for r := 0; r < p.rows; r++ {
		p.pr.Transform(img[r*p.cols:(r+1)*p.cols], inverse)
	}
	for c := 0; c < p.cols; c++ {
		for r := 0; r < p.rows; r++ {
			p.col[r] = img[r*p.cols+c]
		}
		p.pc.Transform(p.col, inverse)
		for r := 0; r < p.rows; r++ {
			img[r*p.cols+c] = p.col[r]
		}
	}
}

// NextPow2 is the smallest power of two that is at least n.
func NextPow2(n int) int {
	if n <= 1 {
		return 1
	}
	return 1 << bits.Len(uint(n-1))
}
