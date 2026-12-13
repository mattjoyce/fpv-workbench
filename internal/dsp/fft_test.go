package dsp

import (
	"errors"
	"math"
	"math/cmplx"
	"math/rand/v2"
	"testing"
)

func naiveDFT(x []complex128) []complex128 {
	n := len(x)
	out := make([]complex128, n)
	for k := range out {
		for j, v := range x {
			out[k] += v * cmplx.Exp(complex(0, -2*math.Pi*float64(j*k)/float64(n)))
		}
	}
	return out
}

func randomSignal(n int, seed uint64) []complex128 {
	r := rand.New(rand.NewPCG(seed, 1))
	x := make([]complex128, n)
	for i := range x {
		x[i] = complex(r.NormFloat64(), r.NormFloat64())
	}
	return x
}

func TestTransformMatchesTheDefinition(t *testing.T) {
	t.Parallel()
	for _, n := range []int{1, 2, 8, 64} {
		x := randomSignal(n, uint64(n))
		want := naiveDFT(x)
		got := append([]complex128(nil), x...)
		p, err := NewPlan(n)
		if err != nil {
			t.Fatal(err)
		}
		p.Transform(got, false)
		for i := range want {
			if cmplx.Abs(got[i]-want[i]) > 1e-9 {
				t.Fatalf("n=%d bin %d: %v, want %v", n, i, got[i], want[i])
			}
		}
	}
}

func TestInverseUndoesTheTransform(t *testing.T) {
	t.Parallel()
	x := randomSignal(1024, 7)
	y := append([]complex128(nil), x...)
	p := PlanFor(1024)
	p.Transform(y, false)
	p.Transform(y, true)
	for i := range x {
		if cmplx.Abs(x[i]-y[i]) > 1e-9 {
			t.Fatalf("sample %d: %v, want %v", i, y[i], x[i])
		}
	}
}

func TestTheTwoDimensionalTransformIsInvertibleAndSeparable(t *testing.T) {
	t.Parallel()
	const rows, cols = 8, 16
	x := randomSignal(rows*cols, 3)
	y := append([]complex128(nil), x...)
	p, err := NewPlan2D(rows, cols)
	if err != nil {
		t.Fatal(err)
	}
	p.Transform(y, false)
	// A transform of rows then columns has its zero frequency at the sum.
	var sum complex128
	for _, v := range x {
		sum += v
	}
	if cmplx.Abs(y[0]-sum) > 1e-9 {
		t.Errorf("DC %v, want %v", y[0], sum)
	}
	p.Transform(y, true)
	for i := range x {
		if cmplx.Abs(x[i]-y[i]) > 1e-9 {
			t.Fatalf("sample %d: %v, want %v", i, y[i], x[i])
		}
	}
}

func TestNextPow2(t *testing.T) {
	t.Parallel()
	for in, want := range map[int]int{-3: 1, 0: 1, 1: 1, 2: 2, 3: 4, 1000: 1024, 1024: 1024, 1025: 2048} {
		if got := NextPow2(in); got != want {
			t.Errorf("NextPow2(%d) = %d, want %d", in, got, want)
		}
	}
}

func TestAPlanRefusesALengthThatIsNotAPowerOfTwo(t *testing.T) {
	t.Parallel()
	if _, err := NewPlan(12); !errors.Is(err, ErrNotPowerOfTwo) {
		t.Errorf("NewPlan(12): %v", err)
	}
	if _, err := NewPlan2D(8, 12); !errors.Is(err, ErrNotPowerOfTwo) {
		t.Errorf("NewPlan2D(8, 12): %v", err)
	}
	if got := PlanFor(12).Len(); got != 16 {
		t.Errorf("PlanFor(12) has length %d", got)
	}
}

func TestMulRoundsEveryProductBeforeTheAdd(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewPCG(9, 9))
	for range 1000 {
		a, b := complex(r.NormFloat64(), r.NormFloat64()), complex(r.NormFloat64(), r.NormFloat64())
		got := Mul(a, b)
		ar, ai, br, bi := real(a), imag(a), real(b), imag(b)
		re, im := float64(ar*br), float64(ai*bi)
		if real(got) != re-im || imag(got) != float64(ar*bi)+float64(ai*br) {
			t.Fatalf("%v * %v = %v", a, b, got)
		}
	}
}
