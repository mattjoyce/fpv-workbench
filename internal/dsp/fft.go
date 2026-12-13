// Package dsp holds the small signal-processing pieces the video work needs: a
// fast Fourier transform and the correlations built on it. It is pure
// arithmetic on slices and holds no state beyond precomputed tables.
package dsp

import (
	"errors"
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

// ErrNotPowerOfTwo means a transform length is not a power of two.
var ErrNotPowerOfTwo = errors.New("dsp: transform length must be a power of two")

// PlanFor makes a plan for the smallest power of two that is at least n, which
// cannot fail.
func PlanFor(n int) *Plan {
	p, _ := NewPlan(NextPow2(n)) // a power of two by construction
	return p
}

// NewPlan makes a plan for length n, which must be a power of two.
func NewPlan(n int) (*Plan, error) {
	if n < 1 || n&(n-1) != 0 {
		return nil, ErrNotPowerOfTwo
	}
	p := &Plan{n: n, rev: make([]int, n), root: make([]complex128, n/2)}
	// The bit reversal of each index over log2(n) bits, built from the one below it
	// with the low bit moved to the top.
	for i := 1; i < n; i++ {
		p.rev[i] = p.rev[i>>1]>>1 | (i&1)*(n>>1)
	}
	for k := range p.root {
		s, c := math.Sincos(-2 * math.Pi * float64(k) / float64(n))
		p.root[k] = complex(c, s)
	}
	return p, nil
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
				a, b := x[start+k], Mul(x[start+k+half], w)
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
func NewPlan2D(rows, cols int) (*Plan2D, error) {
	pr, err := NewPlan(cols)
	if err != nil {
		return nil, err
	}
	pc, err := NewPlan(rows)
	if err != nil {
		return nil, err
	}
	return &Plan2D{rows: rows, cols: cols, pr: pr, pc: pc, col: make([]complex128, rows)}, nil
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

// Mul is the product of two complex numbers with every real product rounded before
// the add, so that arm64, which would otherwise fuse a multiply and an add, and
// amd64 give the same bits.
func Mul(a, b complex128) complex128 {
	ar, ai, br, bi := real(a), imag(a), real(b), imag(b)
	return complex(float64(ar*br)-float64(ai*bi), float64(ar*bi)+float64(ai*br))
}
