package picture

import (
	"bytes"
	"testing"
)

func TestRowShift(t *testing.T) {
	t.Parallel()
	const w, h = 256, 96
	makeFrame := func() Frame {
		f := Frame{Width: w, Height: h, Y: make([]byte, w*h), Cb: make([]byte, w*h/4), Cr: make([]byte, w*h/4)}
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				f.Y[y*w+x] = byte((x / 8) % 2 * 80)
			}
		}
		return f
	}
	for _, tc := range []struct {
		name   string
		change func(Frame)
		want   float64
	}{
		{"unchanged", func(Frame) {}, 0},
		{"four pixel tear", func(f Frame) {
			for x := 0; x < w; x++ {
				f.Y[70*w+x] = byte(((x + 4) / 8) % 2 * 80)
			}
		}, 40},
		{"eight pixel tear", func(f Frame) {
			for x := 0; x < w; x++ {
				f.Y[70*w+x] = byte(((x + 8) / 8) % 2 * 80)
			}
		}, 80},
		{"outside band", func(f Frame) {
			for x := 0; x < w; x++ {
				f.Y[20*w+x] = 0
			}
		}, 0},
		{"right segment", func(f Frame) {
			for x := 128; x < w; x++ {
				f.Y[70*w+x] = byte(((x + 8) / 8) % 2 * 80)
			}
		}, 80},
		{"brightness pulse", func(f Frame) {
			for x := 0; x < w; x++ {
				f.Y[70*w+x] += 40
			}
		}, 0},
		{"global shear", func(f Frame) {
			for y := 0; y < h; y++ {
				for x := 0; x < w; x++ {
					f.Y[y*w+x] = byte(((x + 4*y) / 8) % 2 * 80)
				}
			}
		}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := makeFrame()
			previous := bytes.Clone(f.Y)
			tc.change(f)
			saved := bytes.Clone(f.Y)
			v, err := RowShift(f, previous)
			if err != nil || v == nil || *v != tc.want {
				t.Fatalf("got %v %v, want %v", v, err, tc.want)
			}
			if !bytes.Equal(saved, f.Y) || !bytes.Equal(previous, makeFrame().Y) {
				t.Fatal("modified input")
			}
			v, err = RowShift(f, saved)
			if err != nil || v == nil || *v != 0 {
				t.Fatal("persistent displacement", v, err)
			}
		})
	}
	f := makeFrame()
	if v, err := RowShift(f, nil); v != nil || err != nil {
		t.Fatal(v, err)
	}
	if _, err := RowShift(f, []byte{0}); err == nil {
		t.Fatal("accepted invalid previous")
	}
}

func BenchmarkRowShift(b *testing.B) {
	f := Frame{Width: 720, Height: 480, Y: make([]byte, 720*480), Cb: make([]byte, 360*240), Cr: make([]byte, 360*240)}
	for i := range f.Y {
		f.Y[i] = byte((i*17 + i/720) % 251)
	}
	previous := bytes.Clone(f.Y)
	for b.Loop() {
		if _, err := RowShift(f, previous); err != nil {
			b.Fatal(err)
		}
	}
}

func TestAlignmentRejectsUncorrelatedTexture(t *testing.T) {
	t.Parallel()
	above, row := make([]byte, 128), make([]byte, 128)
	for x := range above {
		above[x] = byte(x % 2 * 80)
		row[x] = byte((x / 2) % 2 * 80)
	}
	// Sampling every second pixel leaves above constant at either zero or 80,
	// while row alternates zero and 80. Every candidate costs exactly 40.
	// Zero minus twice best is 40-80, giving no alignment evidence.
	if gain := matchRows(above, row, 0, 128, true).gain(); gain != 0 {
		t.Fatal(gain)
	}
}

func TestRowShiftEmptyStencil(t *testing.T) {
	t.Parallel()
	for _, size := range [][2]int{{1, 1}, {33, 80}, {128, 48}, {128, 49}} {
		w, h := size[0], size[1]
		f := Frame{Width: w, Height: h, Y: make([]byte, w*h), Cb: make([]byte, ((w+1)/2)*((h+1)/2)), Cr: make([]byte, ((w+1)/2)*((h+1)/2))}
		value, err := RowShift(f, f.Y)
		if err != nil || value == nil || *value != 0 {
			t.Fatal(size, value, err)
		}
	}
}

func TestRowShiftRequiresTemporalFit(t *testing.T) {
	t.Parallel()
	const w, h = 128, 80
	f := Frame{Width: w, Height: h, Y: make([]byte, w*h), Cb: make([]byte, w*h/4), Cr: make([]byte, w*h/4)}
	for y := range h {
		for x := range w {
			f.Y[y*w+x] = byte((x / 8) % 2 * 80)
		}
	}
	previous := bytes.Clone(f.Y)
	for x := range w {
		previous[70*w+x] = 40
		f.Y[70*w+x] = byte(((x + 4) / 8) % 2 * 80)
	}
	// Current spatial alignment explains a 40-code disagreement exactly, but
	// its previous row is flat 40. Every temporal shift costs 40, over half the
	// boundary disagreement. Newly appearing detail cannot establish a tear.
	got, err := RowShift(f, previous)
	if err != nil || got == nil || *got != 0 {
		t.Fatal(got, err)
	}
}

func TestRowMatchShiftAndTies(t *testing.T) {
	t.Parallel()
	above, row := make([]byte, 128), make([]byte, 128)
	for x := range above {
		above[x] = byte(x)
		row[x] = byte(x + 3)
	}
	m := matchRows(above, row, 0, 128, false)
	// Forty-eight samples each differ by three codes until a +3 shift gives
	// exact agreement.
	if m.shift != 3 || m.zero != 144 || m.best != 0 {
		t.Fatal(m)
	}
	for x := range above {
		above[x] = byte(x % 6 * 20)
		row[x] = byte((x + 3) % 6 * 20)
	}
	// A six-pixel ramp repeats with distinct values, so its half-cycle shift of
	// three fits exactly at both -3 and +3. Forty-eight samples differ by 60 at
	// zero shift, and negative wins the tie.
	m = matchRows(above, row, 0, 128, false)
	if m.shift != -3 || m.zero != 2880 || m.best != 0 {
		t.Fatal(m)
	}
	m = matchRows(above, above, 0, 128, false)
	if m.shift != 0 || m.best != 0 {
		t.Fatal(m)
	}
}
