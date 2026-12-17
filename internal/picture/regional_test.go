package picture

import (
	"math"
	"reflect"
	"testing"
)

func TestRegionalHandVectors(t *testing.T) {
	t.Parallel()
	f := Frame{Width: 24, Height: 400, Y: tile(24, 400, [][]byte{{60}}), Cb: tile(12, 200, [][]byte{{128}}), Cr: tile(12, 200, [][]byte{{128}})}
	// One luma row 80 codes above its neighbours inside the first window.
	// d1=160/15, d2=160/14, so jitter=104/21. Chroma has one
	// Cb row 16 codes above neutral, giving (32/7-16/6)/2=20/21.
	for x := range 24 {
		f.Y[76*24+x] = 140
	}
	for x := range 12 {
		f.Cb[38*12+x] = 144
	}
	beforeY, beforeCb, beforeCr := append([]byte(nil), f.Y...), append([]byte(nil), f.Cb...), append([]byte(nil), f.Cr...)
	s, err := Measure(f, nil)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(s.BandRowJit-104.0/21) > 1e-12 || math.Abs(s.BandChromaJit-20.0/21) > 1e-12 || s.BandChromaHF != 0 {
		t.Fatal(s)
	}
	if s.RowJit >= s.BandRowJit {
		t.Fatal("narrow impulse was diluted regionally")
	}
	if !reflect.DeepEqual(f.Y, beforeY) || !reflect.DeepEqual(f.Cb, beforeCb) || !reflect.DeepEqual(f.Cr, beforeCr) {
		t.Fatal("modified borrowed planes")
	}
	// The fixed band excludes both OSD-side rows and the top margin.
	for _, y := range []int{0, 69, 330, 399} {
		for x := range 24 {
			f.Y[y*24+x] = 255
		}
	}
	got, err := Measure(f, nil)
	if err != nil || got.BandRowJit != s.BandRowJit {
		t.Fatal(got, err)
	}
}

func TestRegionalHorizontalChroma(t *testing.T) {
	t.Parallel()
	f := Frame{Width: 24, Height: 400, Y: tile(24, 400, [][]byte{{60}}), Cb: tile(12, 200, [][]byte{{128}}), Cr: tile(12, 200, [][]byte{{128}})}
	// Eight Cb rows alternating 126/130 horizontally have second
	// difference eight. Averaging the flat Cr plane gives four.
	for y := 35; y < 43; y++ {
		for x := range 12 {
			f.Cb[y*12+x] = 126 + byte(x%2)*4
		}
	}
	s, err := Measure(f, nil)
	if err != nil || s.BandChromaHF != 4 || s.ChromaHF != 4.0*8/130 {
		t.Fatal(s, err)
	}
}
