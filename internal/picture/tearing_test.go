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
