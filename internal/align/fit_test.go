package align

import (
	"math"
	"math/rand/v2"
	"testing"
)

// Each reference below rounds every product on its own before adding it, which
// is what amd64 and numpy do. Without the explicit conversions in fit.go, arm64
// fuses the multiply and the add into one rounding and its sums differ in the
// last bits, so the Mac and the CI could pick different shifts.

func refStd(a []float64) float64 {
	m := mean(a)
	var s float64
	for _, x := range a {
		p := (x - m) * (x - m)
		s = unfusedAdd(s, p)
	}
	return math.Sqrt(s / float64(len(a)))
}

func refCorr(a, b []float64) float64 {
	ma, mb := mean(a), mean(b)
	var sab, saa, sbb float64
	for i := range a {
		da, db := a[i]-ma, b[i]-mb
		sab = unfusedAdd(sab, da*db)
		saa = unfusedAdd(saa, da*da)
		sbb = unfusedAdd(sbb, db*db)
	}
	return sab / math.Sqrt(saa*sbb)
}

// unfusedAdd adds a product that has already been rounded to a float64. A
// product passed as an argument is a value of its own, so it cannot be fused
// with the add in here.
//
//go:noinline
func unfusedAdd(s, p float64) float64 { return s + p }

func TestSumsOfProductsRoundTheSameOnEveryMachine(t *testing.T) {
	t.Parallel()
	// Over a long series the sum grows until a product's rounding is lost in it,
	// so short series are where a fused add shows.
	r := rand.New(rand.NewPCG(1, 2))
	for trial := range 2000 {
		n := 3 + trial%8
		a := make([]float64, n)
		b := make([]float64, n)
		for i := range a {
			a[i] = 1000 + 1000*r.Float64()
			b[i] = 1000 + 1000*r.Float64()
		}
		if got, want := std(a), refStd(a); got != want {
			t.Fatalf("std of %v: %v, unfused %v", a, got, want)
		}
		if got, want := corr(a, b), refCorr(a, b); got != want {
			t.Fatalf("corr of %v and %v: %v, unfused %v", a, b, got, want)
		}
	}
	// interp's linear step: v[j] + f*(v[j+1]-v[j]), with the product rounded first.
	tm := []float64{0, 0.3, 0.7, 1.1}
	v := []float64{1013.7, 1999.1, 1201.3, 1777.7}
	q := make([]float64, 0, 400)
	for i := range 400 {
		q = append(q, float64(i)*0.00271)
	}
	got := interp(q, tm, v)
	for i, x := range q {
		j := 0
		for tm[j+1] < x {
			j++
		}
		f := (x - tm[j]) / (tm[j+1] - tm[j])
		if want := unfusedAdd(v[j], f*(v[j+1]-v[j])); x > tm[0] && got[i] != want {
			t.Fatalf("interp at %v: %v, unfused %v", x, got[i], want)
		}
	}
}

// A search over data that cannot tell the shifts apart keeps the shift nearest
// zero, where the first frame is the radio's first row, and not the first shift
// it tried.
func TestATieBetweenShiftsKeepsTheSmallerShift(t *testing.T) {
	t.Parallel()
	p := &pair{bt0: 5}
	for i := range 200 { // 20 s of radio rows
		p.rt = append(p.rt, float64(i)*0.1)
		p.rad[throttle] = append(p.rad[throttle], 1000)
	}
	for i := range 2001 { // a 10 s blackbox log
		p.bt = append(p.bt, 5+float64(i)*0.005)
		p.bb[throttle] = append(p.bb[throttle], 1000)
	}
	f, ok := p.search([]int{throttle})
	if !ok || f.shift != 0 || f.score != 0 {
		t.Fatalf("%+v %v", f, ok)
	}
}
