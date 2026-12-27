// Package clean restores analogue video while preserving the live OSD.
package clean

import (
	"bufio"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/grade"
	"github.com/mattjoyce/fpv-workbench/internal/picture"
)

const maxLookRad = 18

// --- Explicit Data Models (Hickey) ---

type videoMeta struct {
	W, H        int
	CW, CH      int
	N, CN       int
	FPS         float64
	FPSRational string
	Duration    float64
}

// Config holds the settled cleaner policy and the processing bounds for one clip.
type Config struct {
	Mode       string
	TiltDeg    float64
	FocalPx    float64 // at reference width 720; scaled linearly with videoMeta.W
	Workers    int
	Encoder    string // "x264" or "nvenc"
	Timeout    time.Duration
	Grid       int     // 0 = disabled (full clean), 64 = 64x64 cell-adaptive
	LumaLo     float32 // horizontal excess HF threshold where luma cleaning starts
	LumaHi     float32 // horizontal excess HF threshold where luma cleaning reaches 100%
	Grade      string  // none, natural, shadow, punchy, daylight
	OSDRestore bool    // Pass-0 stationary OSD map + damaged OSD glyph cache
	StartS     float64 // optional clip start offset (-ss)
	DurationS  float64 // optional clip duration (-t)
}

type gyroSample struct {
	T          float64 // clip-relative seconds!
	Gx, Gy, Gz float64 // rad/s in Betaflight body frame
}

type gyroSpan struct {
	Path       string
	ClipOffset float64 // seconds into video where BBL frame 0 begins
	StartT     float64
	EndT       float64
	Samples    []gyroSample
}

type gyroTimeline struct {
	Spans []gyroSpan
}

// frame is an immutable value once analyzeAndNotch returns.
type frame struct {
	Idx      int
	Y        []uint8
	NotchedY []uint8
	OSD      []uint8
	Cb       []uint8
	Cr       []uint8
	Sat      float32
	HF       float32
	IsMono   bool
}

// Validate rejects invalid settings before any tools start.
func (c Config) Validate() error {
	if c.Mode != "full" && c.Mode != "stageA" {
		return fmt.Errorf("invalid -mode %q (expected full or stageA)", c.Mode)
	}
	if c.Encoder != "x264" && c.Encoder != "nvenc" {
		return fmt.Errorf("invalid -encoder %q (expected x264 or nvenc)", c.Encoder)
	}
	if c.FocalPx <= 0 || math.IsNaN(c.FocalPx) || math.IsInf(c.FocalPx, 0) {
		return fmt.Errorf("invalid -focal %.3f (must be > 0)", c.FocalPx)
	}
	if c.Grid < 0 || c.Grid > 128 {
		return fmt.Errorf("invalid -grid %d (must be in [0, 128])", c.Grid)
	}
	if !finite(float64(c.LumaLo)) || !finite(float64(c.LumaHi)) || c.LumaLo < 0 || c.LumaHi <= c.LumaLo {
		return fmt.Errorf("invalid luma thresholds: -luma-lo (%.2f) must be < -luma-hi (%.2f)", c.LumaLo, c.LumaHi)
	}
	if c.StartS < 0 || c.DurationS < 0 || !finite(c.StartS) || !finite(c.DurationS) {
		return fmt.Errorf("invalid clip range: -ss=%.3f -t=%.3f", c.StartS, c.DurationS)
	}
	if c.Workers < 1 || c.Workers > 256 {
		return fmt.Errorf("workers must be in [1, 256]")
	}
	if !finite(c.TiltDeg) {
		return fmt.Errorf("tilt must be finite")
	}
	if c.Timeout <= 0 {
		return fmt.Errorf("invalid -timeout %v (must be > 0)", c.Timeout)
	}
	if _, err := grade.Lookup(c.Grade); err != nil {
		return err
	}
	return nil
}

type outBuf struct {
	Idx       int
	Y         []uint8
	Cb        []uint8
	Cr        []uint8
	Cur       *frame
	RawLuma   []float32
	RawChroma []float32
	OSDScores []float32
}

// --- Data Loaders ---

// loadGyroSpan loads a decoded Betaflight CSV, validates float fields and timestamp order,
// and shifts timestamps onto the video clip clock.
func loadGyroSpan(path string, clipOffset float64) (gyroSpan, error) {
	fh, err := os.Open(path) //nolint:gosec // The caller selects a decoded gyro CSV to read.
	if err != nil {
		return gyroSpan{}, err
	}
	defer func() { _ = fh.Close() }()
	r := csv.NewReader(bufio.NewReaderSize(fh, 1<<20))
	r.FieldsPerRecord = -1
	r.TrimLeadingSpace = true
	r.LazyQuotes = true
	hdr, err := r.Read()
	if err != nil {
		return gyroSpan{}, fmt.Errorf("read header %s: %w", path, err)
	}
	cols, err := gyroColumns(hdr)
	if err != nil {
		return gyroSpan{}, fmt.Errorf("%s: %w", path, err)
	}
	minCols := max(cols[0], max(cols[1], max(cols[2], cols[3]))) + 1
	var samples []gyroSample
	var t0 float64
	first := true
	sorted := true
	const d2r = math.Pi / 180.0
	for rowNum := 2; ; rowNum++ {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return gyroSpan{}, fmt.Errorf("%s line %d: %w", path, rowNum, err)
		}
		if len(rec) < minCols {
			continue
		}
		tu, gx, gy, gz, err := parseGyroRow(rec, cols, path, rowNum)
		if err != nil {
			return gyroSpan{}, err
		}
		if first {
			t0 = tu
			first = false
		}
		tClip := clipOffset + (tu-t0)/1e6
		if len(samples) > 0 && tClip < samples[len(samples)-1].T {
			sorted = false
		}
		samples = append(samples, gyroSample{T: tClip, Gx: gx * d2r, Gy: gy * d2r, Gz: gz * d2r})
	}
	if len(samples) < 2 {
		return gyroSpan{}, fmt.Errorf("too few gyro samples in %s", path)
	}
	if !sorted {
		sort.SliceStable(samples, func(i, j int) bool { return samples[i].T < samples[j].T })
	}
	return gyroSpan{
		Path:       path,
		ClipOffset: clipOffset,
		StartT:     samples[0].T,
		EndT:       samples[len(samples)-1].T,
		Samples:    samples,
	}, nil
}

// integrateRotation integrates gyro between tFrom and tTo if both lie inside the same armed span.
func (gt gyroTimeline) integrateRotation(tFrom, tTo, tiltDeg float64) ([9]float64, bool) {
	a, b := tFrom, tTo
	sign := 1.0
	if b < a {
		a, b = b, a
		sign = -1.0
	}
	for sIdx := range gt.Spans {
		sp := &gt.Spans[sIdx]
		if a < sp.StartT || b > sp.EndT {
			continue
		}
		samples := sp.Samples
		idx := sort.Search(len(samples), func(i int) bool { return samples[i].T >= a })
		if idx > 0 {
			idx--
		}
		tilt := tiltDeg * math.Pi / 180.0
		ct, st := math.Cos(tilt), math.Sin(tilt)
		var wxSum, wySum, wzSum float64
		for i := idx; i < len(samples)-1; i++ {
			s0, s1 := samples[i], samples[i+1]
			if s0.T >= b {
				break
			}
			lo := math.Max(s0.T, a)
			hi := math.Min(s1.T, b)
			if hi <= lo {
				continue
			}
			dt := hi - lo
			roll := 0.5 * (s0.Gx + s1.Gx)
			pitch := 0.5 * (s0.Gy + s1.Gy)
			yaw := 0.5 * (s0.Gz + s1.Gz)
			wXc := -pitch
			wYc := -yaw*ct + roll*st
			wZc := roll*ct + yaw*st
			wxSum += wXc * dt * sign
			wySum += wYc * dt * sign
			wzSum += wZc * dt * sign
		}
		return rodrigues64(-wxSum, -wySum, -wzSum), true
	}
	return [9]float64{1, 0, 0, 0, 1, 0, 0, 0, 1}, false
}

// --- Pure Geometry & Math Kernels ---

type mat3 [9]float32

func mat3Mul64(a, b [9]float64) [9]float64 {
	var c [9]float64
	for r := 0; r < 3; r++ {
		for col := 0; col < 3; col++ {
			c[r*3+col] = a[r*3+0]*b[0*3+col] + a[r*3+1]*b[1*3+col] + a[r*3+2]*b[2*3+col]
		}
	}
	return c
}

func rodrigues64(wx, wy, wz float64) [9]float64 {
	theta := math.Sqrt(wx*wx + wy*wy + wz*wz)
	if theta < 1e-9 {
		return [9]float64{1, 0, 0, 0, 1, 0, 0, 0, 1}
	}
	kx, ky, kz := wx/theta, wy/theta, wz/theta
	s, c := math.Sin(theta), math.Cos(theta)
	v := 1 - c
	return [9]float64{
		c + kx*kx*v, kx*ky*v - kz*s, kx*kz*v + ky*s,
		ky*kx*v + kz*s, c + ky*ky*v, ky*kz*v - kx*s,
		kz*kx*v - ky*s, kz*ky*v + kx*s, c + kz*kz*v,
	}
}

func buildHomography(rotation [9]float64, w, h int, fx, fy float64) mat3 {
	cx, cy := float64(w)*0.5, float64(h)*0.5
	K := [9]float64{fx, 0, cx, 0, fy, cy, 0, 0, 1}
	Kinv := [9]float64{1 / fx, 0, -cx / fx, 0, 1 / fy, -cy / fy, 0, 0, 1}
	m := mat3Mul64(K, mat3Mul64(rotation, Kinv))
	var out mat3
	for i := 0; i < 9; i++ {
		out[i] = float32(m[i])
	}
	return out
}

var (
	expLUTClean [256]float32
	expLUTMono  [256]float32
)

func init() {
	for d := 0; d < 256; d++ {
		df := float64(d)
		expLUTClean[d] = float32(math.Exp(-(df * df) / (2.0 * 14.0 * 14.0)))
		expLUTMono[d] = float32(math.Exp(-(df * df) / (2.0 * 26.0 * 26.0)))
	}
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

func clampU8f32(v float32) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(v + 0.5)
}

func med4i(a, b, c, d uint8) int {
	v0, v1, v2, v3 := int(a), int(b), int(c), int(d)
	if v0 > v1 {
		v0, v1 = v1, v0
	}
	if v2 > v3 {
		v2, v3 = v3, v2
	}
	if v0 > v2 {
		v2 = v0
	}
	if v1 > v3 {
		v1 = v3
	}
	return (v1 + v2) >> 1
}

// --- Stage A1: frame Analysis + OSD Mask + NTSC Subcarrier Notch (runs once per frame) ---

func analyzeAndNotch(f *frame, m videoMeta, osdMap *osdMap) error {
	st, err := picture.Measure(picture.Frame{Width: m.W, Height: m.H, Y: f.Y, Cb: f.Cb, Cr: f.Cr}, nil)
	if err != nil {
		return err
	}
	f.Sat = st.Sat
	f.HF = st.HF
	f.IsMono = st.Mono

	// MAX7456 OSD detection: prefer Pass-0 stationary osdMap zone, fallback to strip bands.
	if osdMap != nil && osdMap.CellCount > 0 {
		classifyOSDPixels(f.Y, f.Cb, f.Cr, m, osdMap.Zone, frameOSDThresh, f.OSD)
	} else {
		detectFallbackStripOSD(f, m)
	}
	notchLuma(f, m)
	return nil
}

func notchLuma(f *frame, m videoMeta) {
	W, H := m.W, m.H
	yPlane, osd := f.Y, f.OSD
	// Adaptive horizontal subcarrier notch
	ny := f.NotchedY
	copy(ny, yPlane)
	var globalAlpha float32
	if f.HF > 7.0 {
		globalAlpha = (f.HF - 7.0) * (1.0 / 8.0)
		if globalAlpha > 1.0 {
			globalAlpha = 1.0
		}
	}
	use5 := f.IsMono || f.HF > 12.0
	for y := 0; y < H; y++ {
		row := y * W
		for x := 2; x < W-2; x++ {
			i := row + x
			if osd[i] != 0 {
				continue
			}
			ym1 := int(yPlane[i-1])
			y0 := int(yPlane[i])
			yp1 := int(yPlane[i+1])
			d1 := y0 - ym1
			d2 := yp1 - y0
			alpha := globalAlpha
			if d1*d2 < 0 {
				osc := absInt(d1)
				if a2 := absInt(d2); a2 < osc {
					osc = a2
				}
				if osc > 4 {
					local := float32(osc-4) * (1.0 / 18.0)
					if local > 0.85 {
						local = 0.85
					}
					if local > alpha {
						alpha = local
					}
				}
			}
			if alpha > 0.01 {
				var target float32
				if use5 {
					target = 0.15*float32(yPlane[i-2]) + 0.22*float32(ym1) + 0.26*float32(y0) + 0.22*float32(yp1) + 0.15*float32(yPlane[i+2])
				} else {
					target = 0.25*float32(ym1) + 0.50*float32(y0) + 0.25*float32(yp1)
				}
				ny[i] = clampU8f32(float32(y0) + alpha*(target-float32(y0)))
			}
		}
	}
}

// --- Per-Worker Private scratch (Armstrong: zero shared mutable state) ---

type scratch struct {
	yIn                []uint8
	cbIn, crIn         []uint8
	cbStageB, crStageB []uint8
	// Row accumulators for neighbor-outer MCTF (fits entirely in L1 cache!)
	rowSumY, rowSumW   []float32
	rowSumCb, rowSumCr []float32
	rowSumWC           []float32
	// Guided filter full-res Y buffers
	boxTmp, colSum []float32
	I, II, mI, mII []float32
	a, b, mA, mB   []float32
	uBlur          []float32
	// Guided filter half-res chroma buffers
	cBoxTmp, cColSum   []float32
	cI, cII, cmI, cmII []float32
	cP, cIP, cmP, cmIP []float32
	ca, cb, cmA, cmB   []float32
}

func newScratch(m videoMeta) *scratch {
	return &scratch{
		yIn:      make([]uint8, m.N),
		cbIn:     make([]uint8, m.CN),
		crIn:     make([]uint8, m.CN),
		cbStageB: make([]uint8, m.CN),
		crStageB: make([]uint8, m.CN),
		rowSumY:  make([]float32, m.W),
		rowSumW:  make([]float32, m.W),
		rowSumCb: make([]float32, m.CW),
		rowSumCr: make([]float32, m.CW),
		rowSumWC: make([]float32, m.CW),
		boxTmp:   make([]float32, m.N),
		colSum:   make([]float32, m.W),
		I:        make([]float32, m.N),
		II:       make([]float32, m.N),
		mI:       make([]float32, m.N),
		mII:      make([]float32, m.N),
		a:        make([]float32, m.N),
		b:        make([]float32, m.N),
		mA:       make([]float32, m.N),
		mB:       make([]float32, m.N),
		uBlur:    make([]float32, m.N),
		cBoxTmp:  make([]float32, m.CN),
		cColSum:  make([]float32, m.CW),
		cI:       make([]float32, m.CN),
		cII:      make([]float32, m.CN),
		cmI:      make([]float32, m.CN),
		cmII:     make([]float32, m.CN),
		cP:       make([]float32, m.CN),
		cIP:      make([]float32, m.CN),
		cmP:      make([]float32, m.CN),
		cmIP:     make([]float32, m.CN),
		ca:       make([]float32, m.CN),
		cb:       make([]float32, m.CN),
		cmA:      make([]float32, m.CN),
		cmB:      make([]float32, m.CN),
	}
}

// --- Stage A2: 5-frame Rainbow Chroma Healing ---

func healRainbow5C(m videoMeta, f0, f1, cur, f3, f4 *frame, outCb, outCr []uint8) int64 {
	copy(outCb, cur.Cb)
	copy(outCr, cur.Cr)
	if f0 == nil || f1 == nil || f3 == nil || f4 == nil || cur.IsMono {
		return 0
	}
	CW, CH := m.CW, m.CH
	var healedRows int64
	f0Cb, f1Cb, f3Cb, f4Cb := f0.Cb, f1.Cb, f3.Cb, f4.Cb
	f0Cr, f1Cr, f3Cr, f4Cr := f0.Cr, f1.Cr, f3.Cr, f4.Cr
	curCb, curCr := cur.Cb, cur.Cr

	for y := 0; y < CH; y++ {
		row := y * CW
		trig := false
		for x := 0; x < CW; x++ {
			i := row + x
			refCb := med4i(f0Cb[i], f1Cb[i], f3Cb[i], f4Cb[i])
			refCr := med4i(f0Cr[i], f1Cr[i], f3Cr[i], f4Cr[i])
			cCb, cCr := int(curCb[i]), int(curCr[i])
			if absInt(cCb-refCb)+absInt(cCr-refCr) > 22 {
				if absInt(cCb-128)+absInt(cCr-128) > absInt(refCb-128)+absInt(refCr-128)+14 {
					outCb[i] = uint8(refCb) //nolint:gosec // Median of four bytes remains in [0,255].
					outCr[i] = uint8(refCr) //nolint:gosec // Median of four bytes remains in [0,255].
					trig = true
				}
			}
		}
		if trig {
			healedRows++
		}
	}
	return healedRows
}

// --- Stage C: Row-Major float32 Guided Filters + Fused Unsharp ---

//nolint:funlen // Preserve the profiled row-major sliding sums and their float32 accumulation order.
func boxMeanRowMajor(src, dst, tmp, colSum []float32, w, h, r int) {
	if r <= 0 || w <= 2*r || h <= 2*r {
		copy(dst[:w*h], src[:w*h])
		return
	}
	invWin := float32(1.0) / float32(2*r+1)
	for y := 0; y < h; y++ {
		srow := src[y*w : y*w+w]
		trow := tmp[y*w : y*w+w]
		var sum float32
		for x := 0; x <= r; x++ {
			sum += srow[x]
		}
		for x := 0; x <= r; x++ {
			if x > 0 {
				sum += srow[x+r]
			}
			trow[x] = sum / float32(x+r+1)
		}
		for x := r + 1; x < w-r; x++ {
			sum += srow[x+r] - srow[x-r-1]
			trow[x] = sum * invWin
		}
		for x := w - r; x < w; x++ {
			sum -= srow[x-r-1]
			trow[x] = sum / float32(w-x+r)
		}
	}

	clear(colSum[:w])
	for y := 0; y <= r; y++ {
		trow := tmp[y*w : y*w+w]
		for x := 0; x < w; x++ {
			colSum[x] += trow[x]
		}
	}
	for y := 0; y <= r; y++ {
		if y > 0 {
			addRow := tmp[(y+r)*w : (y+r)*w+w]
			for x := 0; x < w; x++ {
				colSum[x] += addRow[x]
			}
		}
		inv := float32(1.0) / float32(y+r+1)
		drow := dst[y*w : y*w+w]
		for x := 0; x < w; x++ {
			drow[x] = colSum[x] * inv
		}
	}
	for y := r + 1; y < h-r; y++ {
		addRow := tmp[(y+r)*w : (y+r)*w+w]
		subRow := tmp[(y-r-1)*w : (y-r-1)*w+w]
		drow := dst[y*w : y*w+w]
		for x := 0; x < w; x++ {
			v := colSum[x] + addRow[x] - subRow[x]
			colSum[x] = v
			drow[x] = v * invWin
		}
	}
	for y := h - r; y < h; y++ {
		subRow := tmp[(y-r-1)*w : (y-r-1)*w+w]
		inv := float32(1.0) / float32(h-y+r)
		drow := dst[y*w : y*w+w]
		for x := 0; x < w; x++ {
			v := colSum[x] - subRow[x]
			colSum[x] = v
			drow[x] = v * inv
		}
	}
}

func guidedFilterSelfYAndUnsharp(sc *scratch, m videoMeta, yIn, yOut, osd []uint8, r int, eps, unsharpAmt float32) {
	const inv255 = float32(1.0 / 255.0)
	N := m.N
	I, II := sc.I, sc.II
	for i := 0; i < N; i++ {
		iv := float32(yIn[i]) * inv255
		I[i] = iv
		II[i] = iv * iv
	}
	boxMeanRowMajor(I, sc.mI, sc.boxTmp, sc.colSum, m.W, m.H, r)
	boxMeanRowMajor(II, sc.mII, sc.boxTmp, sc.colSum, m.W, m.H, r)

	mI, mII, a, b := sc.mI, sc.mII, sc.a, sc.b
	for i := 0; i < N; i++ {
		mi := mI[i]
		varI := mII[i] - mi*mi
		ai := varI / (varI + eps)
		a[i] = ai
		b[i] = mi - ai*mi
	}
	boxMeanRowMajor(a, sc.mA, sc.boxTmp, sc.colSum, m.W, m.H, r)
	boxMeanRowMajor(b, sc.mB, sc.boxTmp, sc.colSum, m.W, m.H, r)

	mA, mB := sc.mA, sc.mB
	for i := 0; i < N; i++ {
		I[i] = (mA[i]*I[i] + mB[i]) * 255.0
	}
	boxMeanRowMajor(I, sc.uBlur, sc.boxTmp, sc.colSum, m.W, m.H, 1)
	uBlur := sc.uBlur
	for i := 0; i < N; i++ {
		if osd[i] != 0 {
			yOut[i] = yIn[i]
			continue
		}
		v := I[i]
		detail := v - uBlur[i]
		if detail > 2.5 || detail < -2.5 {
			v += unsharpAmt * detail
		}
		yOut[i] = clampU8f32(v)
	}
}

func guidedFilterChromaShared(sc *scratch, m videoMeta, yFull, cbIn, crIn, cbOut, crOut []uint8, r int, eps float32) {
	const inv1020 = float32(1.0 / (4.0 * 255.0))
	W, CW, CH, CN := m.W, m.CW, m.CH, m.CN
	cI, cII := sc.cI, sc.cII
	for y := 0; y < CH; y++ {
		r0 := (y * 2) * W
		r1 := r0 + W
		crow := y * CW
		for x := 0; x < CW; x++ {
			x2 := x * 2
			iv := float32(int(yFull[r0+x2])+int(yFull[r0+x2+1])+int(yFull[r1+x2])+int(yFull[r1+x2+1])) * inv1020
			cI[crow+x] = iv
			cII[crow+x] = iv * iv
		}
	}
	boxMeanRowMajor(cI, sc.cmI, sc.cBoxTmp, sc.cColSum, CW, CH, r)
	boxMeanRowMajor(cII, sc.cmII, sc.cBoxTmp, sc.cColSum, CW, CH, r)

	filterPlane := func(pIn, pOut []uint8) {
		const inv255 = float32(1.0 / 255.0)
		cP, cIP := sc.cP, sc.cIP
		for i := 0; i < CN; i++ {
			pv := float32(pIn[i]) * inv255
			cP[i] = pv
			cIP[i] = cI[i] * pv
		}
		boxMeanRowMajor(cP, sc.cmP, sc.cBoxTmp, sc.cColSum, CW, CH, r)
		boxMeanRowMajor(cIP, sc.cmIP, sc.cBoxTmp, sc.cColSum, CW, CH, r)

		cmI, cmII, cmP, cmIP, ca, cb := sc.cmI, sc.cmII, sc.cmP, sc.cmIP, sc.ca, sc.cb
		for i := 0; i < CN; i++ {
			mi := cmI[i]
			mp := cmP[i]
			varI := cmII[i] - mi*mi
			covIP := cmIP[i] - mi*mp
			ai := covIP / (varI + eps)
			ca[i] = ai
			cb[i] = mp - ai*mi
		}
		boxMeanRowMajor(ca, sc.cmA, sc.cBoxTmp, sc.cColSum, CW, CH, r)
		boxMeanRowMajor(cb, sc.cmB, sc.cBoxTmp, sc.cColSum, CW, CH, r)
		cmA, cmB := sc.cmA, sc.cmB
		for i := 0; i < CN; i++ {
			pOut[i] = clampU8f32((cmA[i]*cI[i] + cmB[i]) * 255.0)
		}
	}
	filterPlane(cbIn, cbOut)
	filterPlane(crIn, crOut)
}

// --- Stage B: Round-2 Optimized Neighbor-Outer MCTF (span-interpolated homography + inlined bilinear) ---

type frameWindow struct {
	Idx       int
	Cur       *frame
	Nbrs5     [5]*frame
	ColorRef  *frame
	ColorDist int
}

// accumulateLumaRow warps ONE neighbor plane across one full row using 16px span-interpolated homography
// and inlined bilinear sampling (single sequential neighbor stream -> high L1 hit rate, zero function call overhead).
//
//nolint:funlen // Keep the profiled span interpolation and bilinear luma loop in one numerical kernel.
func accumulateLumaRow(
	curRow []uint8,
	nbPlane []uint8,
	sumY, sumW []float32,
	width, height int,
	hm mat3,
	fy, bobDy, baseW float32,
	lut *[256]float32,
) {
	_ = nbPlane[width*height-1] // hoist bounds check once per row!
	_ = curRow[width-1]
	_ = sumY[width-1]
	_ = sumW[width-1]
	maxX := float32(width - 2)
	maxY := float32(height - 2)

	h0, h3, h6 := hm[0], hm[3], hm[6]
	nx := hm[1]*fy + hm[2]
	ny := hm[4]*fy + hm[5]
	nd := hm[7]*fy + hm[8]

	const span = 16
	const invSpan = float32(1.0 / span)

	for x0 := 0; x0 < width; x0 += span {
		x1 := x0 + span
		step := float32(span)
		invSt := invSpan
		if x1 > width {
			x1 = width
			step = float32(x1 - x0)
			invSt = 1.0 / step
		}
		// Exact projective endpoints of this 16-pixel span -> linear step inside (16x fewer divisions!)
		if nd > -1e-4 && nd < 1e-4 {
			nx += h0 * step
			ny += h3 * step
			nd += h6 * step
			continue
		}
		invD0 := 1.0 / nd
		sx := nx * invD0
		sy := ny*invD0 + bobDy

		nxEnd := nx + h0*step
		nyEnd := ny + h3*step
		ndEnd := nd + h6*step
		nx, ny, nd = nxEnd, nyEnd, ndEnd
		if ndEnd > -1e-4 && ndEnd < 1e-4 {
			continue
		}
		invD1 := 1.0 / ndEnd
		sxEnd := nxEnd * invD1
		syEnd := nyEnd*invD1 + bobDy
		dsx := (sxEnd - sx) * invSt
		dsy := (syEnd - sy) * invSt

		for x := x0; x < x1; x++ {
			if sx >= 1 && sy >= 1 && sx < maxX && sy < maxY {
				ix := int(sx)
				iy := int(sy)
				fx := sx - float32(ix)
				fy_ := sy - float32(iy)
				idx := iy*width + ix
				v00 := float32(nbPlane[idx])
				v10 := float32(nbPlane[idx+1])
				v01 := float32(nbPlane[idx+width])
				v11 := float32(nbPlane[idx+width+1])
				top := v00 + fx*(v10-v00)
				bot := v01 + fx*(v11-v01)
				val := top + fy_*(bot-top)

				d := int(val) - int(curRow[x])
				if d < 0 {
					d = -d
				}
				if d > 255 {
					d = 255
				}
				wr := baseW * lut[d]
				sumY[x] += wr * val
				sumW[x] += wr
			}
			sx += dsx
			sy += dsy
		}
	}
}

//nolint:funlen // Keep the profiled span interpolation and paired chroma loop in one numerical kernel.
func accumulateChromaRow(
	nbCb, nbCr []uint8,
	sumCb, sumCr, sumWC []float32,
	chromaWidth, chromaHeight int,
	hm mat3,
	fy, weight float32,
) {
	_ = nbCb[chromaWidth*chromaHeight-1]
	_ = nbCr[chromaWidth*chromaHeight-1]
	maxX := float32(chromaWidth - 2)
	maxY := float32(chromaHeight - 2)

	h0, h3, h6 := hm[0], hm[3], hm[6]
	nx := hm[1]*fy + hm[2]
	ny := hm[4]*fy + hm[5]
	nd := hm[7]*fy + hm[8]

	const span = 16
	const invSpan = float32(1.0 / span)
	for x0 := 0; x0 < chromaWidth; x0 += span {
		x1 := x0 + span
		step := float32(span)
		invSt := invSpan
		if x1 > chromaWidth {
			x1 = chromaWidth
			step = float32(x1 - x0)
			invSt = 1.0 / step
		}
		if nd > -1e-4 && nd < 1e-4 {
			nx += h0 * step
			ny += h3 * step
			nd += h6 * step
			continue
		}
		invD0 := 1.0 / nd
		sx, sy := nx*invD0, ny*invD0
		nxEnd, nyEnd, ndEnd := nx+h0*step, ny+h3*step, nd+h6*step
		nx, ny, nd = nxEnd, nyEnd, ndEnd
		if ndEnd > -1e-4 && ndEnd < 1e-4 {
			continue
		}
		invD1 := 1.0 / ndEnd
		dsx := (nxEnd*invD1 - sx) * invSt
		dsy := (nyEnd*invD1 - sy) * invSt

		for x := x0; x < x1; x++ {
			if sx >= 1 && sy >= 1 && sx < maxX && sy < maxY {
				ix := int(sx)
				iy := int(sy)
				fx := sx - float32(ix)
				fy_ := sy - float32(iy)
				idx := iy*chromaWidth + ix
				cb00, cb10 := float32(nbCb[idx]), float32(nbCb[idx+1])
				cb01, cb11 := float32(nbCb[idx+chromaWidth]), float32(nbCb[idx+chromaWidth+1])
				cbTop := cb00 + fx*(cb10-cb00)
				cbBot := cb01 + fx*(cb11-cb01)
				cr00, cr10 := float32(nbCr[idx]), float32(nbCr[idx+1])
				cr01, cr11 := float32(nbCr[idx+chromaWidth]), float32(nbCr[idx+chromaWidth+1])
				crTop := cr00 + fx*(cr10-cr00)
				crBot := cr01 + fx*(cr11-cr01)
				sumCb[x] += weight * (cbTop + fy_*(cbBot-cbTop))
				sumCr[x] += weight * (crTop + fy_*(crBot-crTop))
				sumWC[x] += weight
			}
			sx += dsx
			sy += dsy
		}
	}
}

//nolint:funlen // Preserve the prototype motion-compensation stages and neighbor-outer float32 loop order for this import.
func processFrame(
	sc *scratch,
	win frameWindow,
	m videoMeta,
	gt gyroTimeline,
	cfg Config,
	gridGeom gridGeometry,
	osdMap *osdMap,
	outPool *sync.Pool,
) (out *outBuf, healedRows int64, gyroActive bool) {
	cur := win.Cur
	healedRows = healRainbow5C(m, win.Nbrs5[0], win.Nbrs5[1], cur, win.Nbrs5[3], win.Nbrs5[4], sc.cbIn, sc.crIn)

	focal := cfg.FocalPx * (float64(m.W) / 720.0)
	var yStageB, cbStageB, crStageB []uint8

	if cfg.Mode == "full" && len(gt.Spans) > 0 {
		type Nb struct {
			f     *frame
			HY    mat3
			HC    mat3
			bobDy float32
			baseW float32
		}
		var nbs [4]Nb
		nCount := 0
		tCur := cfg.StartS + float64(cur.Idx)/m.FPS
		offs := [5]int{-2, -1, 0, 1, 2}
		for slot, k := range offs {
			if k == 0 || win.Nbrs5[slot] == nil {
				continue
			}
			nf := win.Nbrs5[slot]
			tN := cfg.StartS + float64(nf.Idx)/m.FPS
			R, ok := gt.integrateRotation(tCur, tN, cfg.TiltDeg)
			if !ok {
				continue
			}
			hy := buildHomography(R, m.W, m.H, focal, focal)
			hc := buildHomography(R, m.CW, m.CH, focal*0.5, focal*0.5)
			var bobDy float32
			if (cur.Idx & 1) != (nf.Idx & 1) {
				if (cur.Idx & 1) == 0 {
					bobDy = -0.5
				} else {
					bobDy = 0.5
				}
			}
			var bw float32 = 0.85
			if k == -2 || k == 2 {
				bw = 0.55
			}
			if !cur.IsMono && nf.IsMono {
				bw *= 0.15
			}
			if cur.IsMono && !nf.IsMono {
				bw *= 1.8
			}
			nbs[nCount] = Nb{f: nf, HY: hy, HC: hc, bobDy: bobDy, baseW: bw}
			nCount++
		}

		if nCount > 0 {
			gyroActive = true
			lut := &expLUTClean
			if cur.IsMono || cur.HF > 11.0 {
				lut = &expLUTMono
			}

			// 1. Luma MCTF: neighbor-outer per row!
			W, H := m.W, m.H
			sumY, sumW := sc.rowSumY, sc.rowSumW
			for y := 0; y < H; y++ {
				row := y * W
				curRow := cur.NotchedY[row : row+W]
				origRow := cur.Y[row : row+W]
				osdRow := cur.OSD[row : row+W]
				dstRow := sc.yIn[row : row+W]
				for x := 0; x < W; x++ {
					sumY[x] = float32(curRow[x])
					sumW[x] = 1.0
				}
				fy := float32(y)
				for n := 0; n < nCount; n++ {
					accumulateLumaRow(curRow, nbs[n].f.NotchedY, sumY, sumW, W, H, nbs[n].HY, fy, nbs[n].bobDy, nbs[n].baseW, lut)
				}
				for x := 0; x < W; x++ {
					if osdRow[x] != 0 {
						dstRow[x] = origRow[x]
					} else {
						dstRow[x] = clampU8f32(sumY[x] / sumW[x])
					}
				}
			}

			// 2. Chroma MCTF at native CW x CH: neighbor-outer per row!
			var hasColorRef bool
			var colorHC mat3
			var colorFade float32
			if cur.IsMono && win.ColorRef != nil {
				tRef := cfg.StartS + float64(win.ColorRef.Idx)/m.FPS
				if R, ok := gt.integrateRotation(tCur, tRef, cfg.TiltDeg); ok {
					hasColorRef = true
					colorHC = buildHomography(R, m.CW, m.CH, focal*0.5, focal*0.5)
					colorFade = float32(math.Max(0.25, 1.0-float64(win.ColorDist)/22.0))
				}
			}
			CW, CH := m.CW, m.CH
			sumCb, sumCr, sumWC := sc.rowSumCb, sc.rowSumCr, sc.rowSumWC
			for y := 0; y < CH; y++ {
				row := y * CW
				cbInRow := sc.cbIn[row : row+CW]
				crInRow := sc.crIn[row : row+CW]
				cbDstRow := sc.cbStageB[row : row+CW]
				crDstRow := sc.crStageB[row : row+CW]
				if cur.IsMono {
					clear(sumCb)
					clear(sumCr)
					clear(sumWC)
				} else {
					for x := 0; x < CW; x++ {
						sumCb[x] = float32(cbInRow[x])
						sumCr[x] = float32(crInRow[x])
						sumWC[x] = 1.0
					}
				}
				fy := float32(y)
				for n := 0; n < nCount; n++ {
					// Never borrow chroma from mono frames or high-sat rainbow transition frames
					if !nbs[n].f.IsMono && nbs[n].f.Sat < 32.0 && (!cur.IsMono || nbs[n].f.Sat > 8.0) {
						accumulateChromaRow(nbs[n].f.Cb, nbs[n].f.Cr, sumCb, sumCr, sumWC, CW, CH, nbs[n].HC, fy, nbs[n].baseW*0.7)
					}
				}
				if hasColorRef {
					// If all neighbors were mono too, pull from gyro-warped nearest color-locked frame
					allZero := true
					for x := 0; x < CW; x++ {
						if sumWC[x] > 0.05 {
							allZero = false
							break
						}
					}
					if allZero {
						accumulateChromaRow(win.ColorRef.Cb, win.ColorRef.Cr, sumCb, sumCr, sumWC, CW, CH, colorHC, fy, 1.0)
						for x := 0; x < CW; x++ {
							if sumWC[x] > 0.05 {
								inv := 1.0 / sumWC[x]
								cbDstRow[x] = clampU8f32(128.0 + colorFade*(sumCb[x]*inv-128.0))
								crDstRow[x] = clampU8f32(128.0 + colorFade*(sumCr[x]*inv-128.0))
							} else {
								cbDstRow[x], crDstRow[x] = 128, 128
							}
						}
						continue
					}
				}
				for x := 0; x < CW; x++ {
					if sumWC[x] > 0.05 {
						inv := 1.0 / sumWC[x]
						cbDstRow[x] = clampU8f32(sumCb[x] * inv)
						crDstRow[x] = clampU8f32(sumCr[x] * inv)
					} else {
						cbDstRow[x], crDstRow[x] = cbInRow[x], crInRow[x]
					}
				}
			}
			yStageB, cbStageB, crStageB = sc.yIn, sc.cbStageB, sc.crStageB
		} else {
			yStageB, cbStageB, crStageB = cur.NotchedY, sc.cbIn, sc.crIn
		}
	} else {
		yStageB, cbStageB, crStageB = cur.NotchedY, sc.cbIn, sc.crIn
	}

	out = outPool.Get().(*outBuf)
	out.Idx = win.Idx

	var epsY float32 = 0.0012
	if cur.IsMono {
		epsY = 0.004
	}
	guidedFilterSelfYAndUnsharp(sc, m, yStageB, out.Y, cur.OSD, 2, epsY, 0.35)
	guidedFilterChromaShared(sc, m, yStageB, cbStageB, crStageB, out.Cb, out.Cr, 2, 0.008)
	out.Cur = cur
	if cfg.Grid > 0 && gridGeom.G > 0 {
		scoreCells(cur, out.Cb, out.Cr, m, gridGeom, cfg.LumaLo, cfg.LumaHi, out.RawLuma, out.RawChroma)
	}
	if osdMap != nil && cfg.OSDRestore {
		if cfg.Grid == osdMap.Grid && len(out.RawLuma) == osdMap.Grid*osdMap.Grid {
			out.OSDScores = out.RawLuma
		} else {
			if cap(out.OSDScores) < osdMap.Grid*osdMap.Grid {
				out.OSDScores = make([]float32, osdMap.Grid*osdMap.Grid)
			} else {
				out.OSDScores = out.OSDScores[:osdMap.Grid*osdMap.Grid]
			}
			tmpC := make([]float32, osdMap.Grid*osdMap.Grid)
			scoreCells(cur, out.Cb, out.Cr, m, osdMap.Geom, cfg.LumaLo, cfg.LumaHi, out.OSDScores, tmpC)
		}
	} else {
		out.OSDScores = nil
	}
	return out, healedRows, gyroActive
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func gyroColumns(hdr []string) ([4]int, error) {
	col := func(name string) int {
		for i, h := range hdr {
			if strings.TrimSpace(h) == name {
				return i
			}
		}
		return -1
	}
	iT := col("time (us)")
	iX, iY, iZ := col("gyroADC[0]"), col("gyroADC[1]"), col("gyroADC[2]")
	if iT < 0 || iX < 0 || iY < 0 || iZ < 0 {
		return [4]int{}, fmt.Errorf("missing time/gyroADC columns")
	}
	return [4]int{iT, iX, iY, iZ}, nil
}

// parseGyroRow reads one time and gyro row, returning errors that name the file and line.
func parseGyroRow(rec []string, cols [4]int, path string, rowNum int) (tu, gx, gy, gz float64, err error) {
	iT, iX, iY, iZ := cols[0], cols[1], cols[2], cols[3]
	if iT >= len(rec) || iX >= len(rec) || iY >= len(rec) || iZ >= len(rec) {
		return 0, 0, 0, 0, fmt.Errorf("%s line %d: short row (%d cols)", path, rowNum, len(rec))
	}
	tu, err = strconv.ParseFloat(strings.TrimSpace(rec[iT]), 64)
	if err != nil || math.IsNaN(tu) || math.IsInf(tu, 0) {
		return 0, 0, 0, 0, fmt.Errorf("%s line %d: invalid time %q", path, rowNum, rec[iT])
	}
	gx, e1 := strconv.ParseFloat(strings.TrimSpace(rec[iX]), 64)
	gy, e2 := strconv.ParseFloat(strings.TrimSpace(rec[iY]), 64)
	gz, e3 := strconv.ParseFloat(strings.TrimSpace(rec[iZ]), 64)
	if e1 != nil || e2 != nil || e3 != nil || !finite(gx) || !finite(gy) || !finite(gz) {
		return 0, 0, 0, 0, fmt.Errorf("%s line %d: invalid gyroADC (%q,%q,%q)", path, rowNum, rec[iX], rec[iY], rec[iZ])
	}
	return tu, gx, gy, gz, nil
}
