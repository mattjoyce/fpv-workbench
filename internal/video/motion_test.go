package video

import (
	"bytes"
	"math"
	"math/rand/v2"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

// waves are many waves of random frequency, direction and phase, fixed by a seed,
// so a picture of them has detail at every scale as a real scene does.
type wave struct{ fx, fy, phase, amp float64 }

func waves(seed uint64) []wave {
	r := rand.New(rand.NewPCG(seed, 2))
	out := make([]wave, 60)
	for i := range out {
		f := 0.05 + 0.9*r.Float64()
		a := 2 * math.Pi * r.Float64()
		out[i] = wave{f * math.Cos(a), f * math.Sin(a), 2 * math.Pi * r.Float64(), 6 / (0.3 + f)}
	}
	return out
}

var scene = waves(11)

// texture is a picture of the scene, sampled at a point that has been moved, so a
// shift or a turn of the picture is exact to any fraction of a pixel.
func texture(w, h int, sample func(x, y float64) (float64, float64)) []byte {
	f := make([]byte, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			u, v := sample(float64(x), float64(y))
			val := 128.0
			for _, c := range scene {
				val += c.amp * math.Sin(c.fx*u+c.fy*v+c.phase)
			}
			f[y*w+x] = byte(math.Max(0, math.Min(255, math.Round(val))))
		}
	}
	return f
}

func TestAShiftOfThePictureIsMeasuredToAFractionOfAPixel(t *testing.T) {
	t.Parallel()
	const w, h = 160, 106
	for _, c := range []struct{ dx, dy float64 }{{2.37, -1.2}, {-4.6, 0.4}, {0, 0}, {7.25, 3.5}} {
		est, ok := NewEstimator(w, h)
		if !ok {
			t.Fatal("no estimator")
		}
		if _, ok := est.Push(texture(w, h, func(x, y float64) (float64, float64) { return x, y })); ok {
			t.Fatal("the first frame has nothing before it, so it must not give a motion")
		}
		// The picture moves by (dx, dy), so what is at x now was at x-dx before.
		m, ok := est.Push(texture(w, h, func(x, y float64) (float64, float64) { return x - c.dx, y - c.dy }))
		if !ok {
			t.Fatal("the second frame gave no motion")
		}
		// The window that tapers a patch pulls a shift a little toward zero, about
		// 8 per cent whatever its size. It is a gain, and the fit against the gyro
		// finds the gain with the rest of the mapping, so what matters is that the
		// measure is linear in the shift and has the right sign.
		for _, p := range [][2]float64{{m.DX, c.dx}, {m.DY, c.dy}} {
			if got, want := p[0], p[1]; math.Abs(got-want) > 0.1+0.15*math.Abs(want) || (want != 0 && got/want < 0.8) {
				t.Errorf("shift (%.2f, %.2f) measured as (%.3f, %.3f)", c.dx, c.dy, m.DX, m.DY)
			}
		}
		if math.Abs(m.Roll) > 0.005 {
			t.Errorf("a pure shift measured as a turn of %.4f rad", m.Roll)
		}
		if m.Quality < 0.04 {
			t.Errorf("a clean shift has a peak of only %.2f", m.Quality)
		}
	}
}

func TestATurnOfThePictureIsMeasuredWithItsSign(t *testing.T) {
	t.Parallel()
	const w, h = 160, 106
	cx, cy := float64(w)/2, float64(h)/2
	for _, theta := range []float64{0.02, -0.03} {
		est, _ := NewEstimator(w, h)
		est.Push(texture(w, h, func(x, y float64) (float64, float64) { return x, y }))
		// The picture turns by theta, clockwise on the screen for a positive angle
		// with y down, so a point now was where the inverse turn puts it.
		c, s := math.Cos(theta), math.Sin(theta)
		m, _ := est.Push(texture(w, h, func(x, y float64) (float64, float64) {
			dx, dy := x-cx, y-cy
			return cx + c*dx + s*dy, cy - s*dx + c*dy
		}))
		if math.Abs(m.Roll-theta) > 0.006 {
			t.Errorf("a turn of %.3f rad measured as %.4f", theta, m.Roll)
		}
	}
}

func TestAPictureOfNothingHasNoContrastAndARealOneHasSome(t *testing.T) {
	t.Parallel()
	const w, h = 160, 106
	est, _ := NewEstimator(w, h)
	flat := make([]byte, w*h)
	for i := range flat {
		flat[i] = 20
	}
	est.Push(flat)
	m, _ := est.Push(flat)
	if m.Contrast > 0.01 {
		t.Errorf("a flat picture has contrast %.3f", m.Contrast)
	}
	est, _ = NewEstimator(w, h)
	img := texture(w, h, func(x, y float64) (float64, float64) { return x, y })
	est.Push(img)
	if m, _ = est.Push(img); m.Contrast < 15 {
		t.Errorf("a textured picture has contrast %.1f", m.Contrast)
	}
}

func TestAPictureTooSmallToHoldTwoPatchesGivesNoEstimator(t *testing.T) {
	t.Parallel()
	if _, ok := NewEstimator(100, 106); ok {
		t.Error("a 100 pixel wide picture cannot hold two patches")
	}
	if _, ok := NewEstimator(160, 40); ok {
		t.Error("a 40 pixel tall picture cannot hold a patch")
	}
}

func TestABlackPictureGivesNoShiftAndNeverNaN(t *testing.T) {
	t.Parallel()
	const w, h = 160, 106
	for _, level := range []byte{0, 16} { // black, and one grey: either has nothing left once its mean is out
		est, _ := NewEstimator(w, h)
		flat := make([]byte, w*h)
		for i := range flat {
			flat[i] = level
		}
		est.Push(flat)
		m, ok := est.Push(flat)
		if !ok {
			t.Fatal("no motion")
		}
		for _, v := range []float64{m.DX, m.DY, m.Roll, m.Quality, m.Contrast} {
			if math.IsNaN(v) || math.IsInf(v, 0) {
				t.Fatalf("level %d gave %+v", level, m)
			}
		}
		if m.DX != 0 || m.DY != 0 || m.Roll != 0 || m.Quality != 0 {
			t.Errorf("level %d: a picture with nothing in it moved: %+v", level, m)
		}
	}
}

func TestASeriesWithANaNSampleStillMakesATraceFile(t *testing.T) {
	t.Parallel()
	s := sampleSeries()
	s.DX[1] = math.NaN()
	var buf bytes.Buffer
	if err := traces.Write(&buf, s.File()); err != nil {
		t.Fatal(err)
	}
}
