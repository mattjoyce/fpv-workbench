// Package video measures how the camera moved from a clip's pictures. It turns
// a clip into a short series, one sample for each pair of frames, that says how
// far the picture slid sideways and up and down and how far it turned. The
// series is a value: the alignment reads it and never the pictures.
package video

import (
	"math"

	"github.com/mattjoyce/fpv-workbench/internal/dsp"
)

// block is the side of the square patches whose shift is measured. Two of them
// sit side by side in the middle of the picture: the middle is where the
// goggles' on-screen display is least often, and two patches give the turn of
// the picture as well as its slide.
const block = 64

// patch is the side of the picture that goes into each patch, set in the middle
// of a block of zeros, so a shift cannot wrap round the patch's edge.
const patch = 48

// Motion is how the picture moved between two frames. DX and DY are the slide
// of the picture content in pixels of the analysis width, DX to the right and DY
// down; Roll is its turn in radians, clockwise on the screen. Quality is how
// well the patches agreed with a pure slide, from 0 (not at all) to 1. Contrast
// is the spread of the grey levels in the patches, in levels of 255: a picture of
// nothing, such as a camera with no power, has almost none.
type Motion struct {
	DX, DY, Roll, Quality, Contrast float64
}

// Estimator measures motion between consecutive frames of one clip. It keeps
// the spectra of the last frame only, so it uses memory for two frames however
// long the clip is. It is not safe for use by two goroutines.
type Estimator struct {
	w, h   int
	x0, y0 [2]int // top left of the left and right patches
	plan   *dsp.Plan2D
	window []float64
	prev   [2][]complex128
	cur    [2][]complex128
	cross  []complex128
	have   bool
	// spread is the standard deviation of the grey levels in each patch of the
	// frame last loaded, and spreadPrev that of the one before.
	spread, spreadPrev [2]float64
}

// NewEstimator makes an estimator for frames of w by h pixels, both at least
// large enough to hold two patches side by side.
func NewEstimator(w, h int) (*Estimator, bool) {
	if w < 128 || h < patch+h*17/100 {
		return nil, false
	}
	plan, err := dsp.NewPlan2D(block, block)
	if err != nil {
		return nil, false
	}
	e := &Estimator{w: w, h: h, plan: plan, window: hann(patch), cross: make([]complex128, block*block)}
	// The patches sit above the middle of the picture and either side of the
	// crosshair, clear of the readouts along the edges.
	cx := w / 2
	gap := w / 16
	top := h * 17 / 100
	e.x0 = [2]int{cx - gap - patch, cx + gap}
	e.y0 = [2]int{top, top}
	for i := range e.prev {
		e.prev[i] = make([]complex128, block*block)
		e.cur[i] = make([]complex128, block*block)
	}
	return e, true
}

func hann(n int) []float64 {
	win := make([]float64, n*n)
	for y := 0; y < n; y++ {
		wy := 0.5 - float64(0.5*math.Cos(2*math.Pi*(float64(y)+0.5)/float64(n)))
		for x := 0; x < n; x++ {
			wx := 0.5 - float64(0.5*math.Cos(2*math.Pi*(float64(x)+0.5)/float64(n)))
			win[y*n+x] = float64(wx * wy)
		}
	}
	return win
}

// Push takes the next frame, as w*h grey values. The first frame has nothing
// before it, so it returns false; every later one returns the motion since the
// frame before.
func (e *Estimator) Push(frame []byte) (Motion, bool) {
	for i := range e.cur {
		e.load(frame, i)
		e.plan.Transform(e.cur[i], false)
	}
	defer func() {
		e.prev, e.cur = e.cur, e.prev
		e.spreadPrev = e.spread
		e.have = true
	}()
	if !e.have {
		return Motion{}, false
	}
	var dx, dy, q [2]float64
	for i := range e.cur {
		dx[i], dy[i], q[i] = e.shift(e.prev[i], e.cur[i])
	}
	return Motion{
		DX:      (dx[0] + dx[1]) / 2,
		DY:      (dy[0] + dy[1]) / 2,
		Roll:    (dy[1] - dy[0]) / float64(e.x0[1]+patch/2-e.x0[0]-patch/2),
		Quality: (q[0] + q[1]) / 2,
		// The later frame's spread, which is the one the shift was read in.
		Contrast: (e.spread[0] + e.spread[1]) / 2,
	}, true
}

// load puts a windowed patch with its mean taken out into e.cur[i], and zeros
// round it.
func (e *Estimator) load(frame []byte, i int) {
	dst := e.cur[i]
	clear(dst)
	var sum, wsum float64
	for y := 0; y < patch; y++ {
		row := frame[(e.y0[i]+y)*e.w+e.x0[i]:]
		for x := 0; x < patch; x++ {
			w := e.window[y*patch+x]
			sum += float64(float64(row[x]) * w)
			wsum += w
		}
	}
	mean := sum / wsum
	var sq float64
	for y := 0; y < patch; y++ {
		row := frame[(e.y0[i]+y)*e.w+e.x0[i]:]
		for x := 0; x < patch; x++ {
			d := float64(row[x]) - mean
			dst[y*block+x] = complex(d*e.window[y*patch+x], 0)
			sq += float64(float64(d*d) * e.window[y*patch+x])
		}
	}
	e.spread[i] = math.Sqrt(sq / wsum)
}

// shift finds how far the content of cur lies from where prev had it, by phase
// correlation, to a fraction of a pixel. Quality is the height of the peak.
func (e *Estimator) shift(prev, cur []complex128) (dx, dy, quality float64) {
	var mx float64
	for k := range e.cross {
		c := dsp.Mul(cur[k], complex(real(prev[k]), -imag(prev[k])))
		e.cross[k] = c
		if a := float64(real(c)*real(c)) + float64(imag(c)*imag(c)); a > mx {
			mx = a
		}
	}
	// A picture with nothing in it, black or any one grey, has no spectrum once its
	// mean is taken out, and there is no shift to find: 0 over 0 would be NaN, which
	// no trace file can hold.
	if mx == 0 {
		return 0, 0, 0
	}
	// A floor under the magnitude keeps the frequencies that hold only noise
	// from counting as much as the ones that hold the picture.
	floor := 1e-3 * math.Sqrt(mx)
	for k, c := range e.cross {
		norm := math.Hypot(real(c), imag(c)) + floor
		e.cross[k] = complex(real(c)/norm, imag(c)/norm)
	}
	e.plan.Transform(e.cross, true)
	best, bi := math.Inf(-1), 0
	for k, c := range e.cross {
		if v := real(c); v > best {
			best, bi = v, k
		}
	}
	px, py := bi%block, bi/block
	at := func(x, y int) float64 { return real(e.cross[((y+block)%block)*block+(x+block)%block]) }
	fx := subpixel(at(px-1, py), best, at(px+1, py))
	fy := subpixel(at(px, py-1), best, at(px, py+1))
	dx, dy = wrap(px)+fx, wrap(py)+fy
	return dx, dy, math.Max(0, math.Min(1, best))
}

// wrap turns an index of a circular correlation into a signed shift.
func wrap(i int) float64 {
	if i >= block/2 {
		return float64(i - block)
	}
	return float64(i)
}

// subpixel is the offset of the top of a parabola through three samples, in
// the range of half a sample either way.
func subpixel(l, c, r float64) float64 {
	d := l - 2*c + r
	if d == 0 {
		return 0
	}
	return math.Max(-0.5, math.Min(0.5, 0.5*(l-r)/d))
}
