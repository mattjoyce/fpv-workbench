package picture

import (
	"math"
	"reflect"
	"testing"
)

func regionalFrame() Frame {
	return Frame{Width: 24, Height: 400, Y: tile(24, 400, [][]byte{{60}}), Cb: tile(12, 200, [][]byte{{128}}), Cr: tile(12, 200, [][]byte{{128}})}
}

func TestRegionalHandVectors(t *testing.T) {
	t.Parallel()
	f := regionalFrame()
	// Luma impulse inside a full window gives 160/15-80/14=104/21.
	for x := range 24 {
		f.Y[76*24+x] = 140
	}
	// A 16-code Cb row impulse inside eight rows gives
	// (32/7-16/6)/2=20/21 after averaging the flat Cr plane.
	for x := range 12 {
		f.Cb[36*12+x] = 144
	}
	y, cb, cr := append([]byte(nil), f.Y...), append([]byte(nil), f.Cb...), append([]byte(nil), f.Cr...)
	s, err := Measure(f, nil)
	if err != nil || math.Abs(s.BandRowJit-104.0/21) > 1e-12 || s.BandChromaHF != 0 {
		t.Fatal(s, err)
	}
	if s.RowJit >= s.BandRowJit {
		t.Fatal("regional impulse diluted")
	}
	if !reflect.DeepEqual(f.Y, y) || !reflect.DeepEqual(f.Cb, cb) || !reflect.DeepEqual(f.Cr, cr) {
		t.Fatal("modified borrowed planes")
	}
	for _, row := range []int{0, 47, 330, 399} {
		for x := range 24 {
			f.Y[row*24+x] = 255
		}
	}
	got, err := Measure(f, nil)
	if err != nil || got.BandRowJit != s.BandRowJit {
		t.Fatal(got, err)
	}
}

func TestRegionalHorizontalChroma(t *testing.T) {
	t.Parallel()
	f := regionalFrame()
	// Eight rows with Cb second difference eight, averaged with flat Cr,
	// give HF four. The original fixed band includes only five of these rows.
	for y := 32; y < 40; y++ {
		for x := range 12 {
			f.Cb[y*12+x] = 126 + byte(x%2)*4
		}
	}
	s, err := Measure(f, nil)
	if err != nil || s.BandChromaHF != 4 || s.ChromaHF != 4.0*5/130 {
		t.Fatal(s, err)
	}
}

func TestRegionalFinalWindowStaysFullSize(t *testing.T) {
	t.Parallel()
	f := regionalFrame()
	for x := range 24 {
		f.Y[328*24+x] = 140
	}
	// The anchored [314,330) window contains two adjacent differences
	// and only one two-row difference, giving 160/15-40/14=164/21.
	s, err := Measure(f, nil)
	if err != nil || math.Abs(s.BandRowJit-164.0/21) > 1e-12 {
		t.Fatal(s, err)
	}
}

func TestChromaBurstHandVectors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name             string
		changed          int
		opposite, global bool
		want             float64
	}{
		{"one row", 12, false, false, 8},
		{"half row", 6, false, false, 4},
		{"minority text", 5, false, false, 0},
		{"opposite colours", 12, true, false, 8},
		{"global colour motion", 12, false, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := regionalFrame()
			cb, cr := append([]byte(nil), f.Cb...), append([]byte(nil), f.Cr...)
			for y := 24; y < 165; y++ {
				if !tc.global && y != 36 {
					continue
				}
				for x := 0; x < tc.changed; x++ {
					f.Cb[y*12+x] = 144
					if tc.opposite && x%2 == 0 {
						f.Cb[y*12+x] = 112
					}
				}
			}
			// Cb absolute change 16, Cr zero gives eight per changed pixel.
			// Half a row averages middle values zero/eight to four. Minority text
			// leaves the row median zero. Global row change subtracts itself.
			before := append([]byte(nil), f.Cb...)
			got, err := ChromaBurst(f, f.Y, cb, cr)
			if err != nil || got == nil || *got != tc.want {
				t.Fatal(got, err)
			}
			if !reflect.DeepEqual(before, f.Cb) || !reflect.DeepEqual(cb, tile(12, 200, [][]byte{{128}})) {
				t.Fatal("modified borrowed planes")
			}
		})
	}
}

func TestChromaBurstMissingAndBadPrevious(t *testing.T) {
	t.Parallel()
	f := regionalFrame()
	if got, err := ChromaBurst(f, nil, nil, nil); err != nil || got != nil {
		t.Fatal(got, err)
	}
	if _, err := ChromaBurst(f, f.Y, f.Cb, nil); err == nil {
		t.Fatal("accepted bad previous chroma")
	}
}

func TestChromaBurstHalfRowsAndEmptyBand(t *testing.T) {
	t.Parallel()
	f := Frame{Width: 24, Height: 80, Y: tile(24, 80, [][]byte{{60}}), Cb: tile(12, 40, [][]byte{{128}}), Cr: tile(12, 40, [][]byte{{128}})}
	cb, cr := append([]byte(nil), f.Cb...), append([]byte(nil), f.Cr...)
	for y := 24; y < 32; y++ {
		for x := range 12 {
			f.Cb[y*12+x] = 144
		}
	}
	// Eight row medians are eight and eight are zero. Their median is
	// four, so the local burst is eight minus four, also four.
	got, err := ChromaBurst(f, f.Y, cb, cr)
	if err != nil || got == nil || *got != 4 {
		t.Fatal(got, err)
	}
	tiny := Frame{Width: 1, Height: 1, Y: []byte{60}, Cb: []byte{128}, Cr: []byte{128}}
	got, err = ChromaBurst(tiny, tiny.Y, tiny.Cb, tiny.Cr)
	if err != nil || got == nil || *got != 0 {
		t.Fatal("empty band is measured zero", got, err)
	}
}

func TestChromaBurstRejectsLumaMotion(t *testing.T) {
	t.Parallel()
	for _, delta := range []byte{4, 8, 16} {
		f := regionalFrame()
		y, cb, cr := append([]byte(nil), f.Y...), append([]byte(nil), f.Cb...), append([]byte(nil), f.Cr...)
		for x := range 12 {
			f.Cb[36*12+x] = 144
		}
		for row := 72; row < 74; row++ {
			for x := range 24 {
				f.Y[row*24+x] += delta
			}
		}
		// Chroma changes eight codes after plane averaging. The matching
		// luma change is subtracted in the same cells before the medians.
		got, err := ChromaBurst(f, y, cb, cr)
		if err != nil || got == nil || *got != max(0, 8-float64(delta)) {
			t.Fatal(got, err)
		}
	}
}

func TestChromaBurstSharesSpatialWindow(t *testing.T) {
	t.Parallel()
	f := regionalFrame()
	for y := 24; y < 32; y++ {
		for x := range 12 {
			f.Cb[y*12+x] = 96 + byte(x%2)*64
		}
	}
	y, cb, cr := append([]byte(nil), f.Y...), append([]byte(nil), f.Cb...), append([]byte(nil), f.Cr...)
	for x := range 12 {
		f.Cb[70*12+x] = 144
	}
	// The stable high-detail window has HF 64 and zero colour change.
	// A separate window's eight-code colour burst cannot corroborate it.
	got, err := ChromaBurst(f, y, cb, cr)
	if err != nil || got == nil || *got != 0 {
		t.Fatal(got, err)
	}
}

func TestChromaBurstBorrowsAllPlanes(t *testing.T) {
	t.Parallel()
	f, previous := regionalFrame(), regionalFrame()
	f.Y[72*24] = 70
	f.Cb[36*12] = 144
	f.Cr[36*12+1] = 112
	planes := [][]byte{f.Y, f.Cb, f.Cr, previous.Y, previous.Cb, previous.Cr}
	before := make([][]byte, len(planes))
	for i, p := range planes {
		before[i] = append([]byte(nil), p...)
	}
	if _, err := ChromaBurst(f, previous.Y, previous.Cb, previous.Cr); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(planes, before) {
		t.Fatal("modified borrowed planes")
	}
}

func TestChromaBurstOddWidthCells(t *testing.T) {
	t.Parallel()
	f := Frame{Width: 1, Height: 80, Y: tile(1, 80, [][]byte{{60}}), Cb: tile(1, 40, [][]byte{{128}}), Cr: tile(1, 40, [][]byte{{128}})}
	y, cb, cr := append([]byte(nil), f.Y...), append([]byte(nil), f.Cb...), append([]byte(nil), f.Cr...)
	f.Cb[36] = 144
	f.Y[72] = 64
	f.Y[73] = 64
	// The edge chroma cell covers two luma pixels. Their mean change is
	// four, so the eight-code colour change leaves burst four.
	got, err := ChromaBurst(f, y, cb, cr)
	if err != nil || got == nil || *got != 4 {
		t.Fatal(got, err)
	}
}
