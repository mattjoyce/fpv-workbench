package clean

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/picture"
)

// Exercise the actual pre-stage, not a second call to picture.Measure here.
func TestCleanerUsesPictureVectors(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile("../picture/testdata/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Vectors []struct {
			Name          string
			Width, Height int
			Y, Cb, Cr     [][]byte
			Expected      picture.Stats
		}
	}
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	if len(file.Vectors) == 0 {
		t.Fatal("no picture vectors")
	}
	for _, v := range file.Vectors {
		t.Run(v.Name, func(t *testing.T) {
			t.Parallel()
			m := videoMeta{W: v.Width, H: v.Height, CW: (v.Width + 1) / 2, CH: (v.Height + 1) / 2}
			m.N, m.CN = m.W*m.H, m.CW*m.CH
			f := &frame{Y: tilePlane(m.W, m.H, v.Y), Cb: tilePlane(m.CW, m.CH, v.Cb), Cr: tilePlane(m.CW, m.CH, v.Cr), NotchedY: make([]byte, m.N), OSD: make([]byte, m.N)}
			if err := analyzeAndNotch(f, m, nil); err != nil {
				t.Fatal(err)
			}
			if f.Sat != v.Expected.Sat || f.HF != v.Expected.HF || f.IsMono != v.Expected.Mono {
				t.Fatalf("got sat=%v hf=%v mono=%v, want %+v", f.Sat, f.HF, f.IsMono, v.Expected)
			}
		})
	}
}

func tilePlane(w, h int, tile [][]byte) []byte {
	p := make([]byte, w*h)
	for y := range h {
		for x := range w {
			p[y*w+x] = tile[y%len(tile)][x%len(tile[y%len(tile)])]
		}
	}
	return p
}
