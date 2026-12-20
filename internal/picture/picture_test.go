package picture

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"reflect"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

func tile(w, h int, rows [][]byte) []byte {
	p := make([]byte, w*h)
	for y := range h {
		for x := range w {
			row := rows[y%len(rows)]
			p[y*w+x] = row[x%len(row)]
		}
	}
	return p
}

func TestCommittedVectors(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("testdata/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Vectors []struct {
			Name                string
			Width, Height       int
			Y, Cb, Cr, Previous [][]byte
			Expected            Stats
		}
	}
	if err := json.Unmarshal(b, &file); err != nil {
		t.Fatal(err)
	}
	for _, v := range file.Vectors {
		t.Run(v.Name, func(t *testing.T) {
			t.Parallel()
			f := Frame{v.Width, v.Height, tile(v.Width, v.Height, v.Y), tile((v.Width+1)/2, (v.Height+1)/2, v.Cb), tile((v.Width+1)/2, (v.Height+1)/2, v.Cr)}
			var prev []byte
			if v.Previous != nil {
				prev = tile(v.Width, v.Height, v.Previous)
			}
			before := append([]byte(nil), f.Y...)
			got, err := Measure(f, prev)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, v.Expected) {
				t.Fatalf("got %+v want %+v", got, v.Expected)
			}
			if !bytes.Equal(before, f.Y) {
				t.Fatal("modified input")
			}
		})
	}
}

func TestCanonicalBandAndFloat32(t *testing.T) {
	t.Parallel()
	f := Frame{24, 80, make([]byte, 24*80), tile(12, 40, [][]byte{{128}}), tile(12, 40, [][]byte{{128}})}
	// One sampled luma impulse. 29 sampled rows times four columns = 116.
	// HF numerator is half of 160, so float32(80)/float32(116).
	f.Y[8*24+8] = 80
	s, err := Measure(f, nil)
	if err != nil {
		t.Fatal(err)
	}
	if s.HF != float32(80)/116 || math.Abs(s.LumaMean-1.0/24) > 1e-14 {
		t.Fatalf("%+v", s)
	}
	// Impulses beyond canonical bands do not change sat or HF.
	f.Y[70*24+8] = 240
	f.Cb[35*12+4] = 255
	s2, err := Measure(f, nil)
	if err != nil || s2.Sat != s.Sat || s2.HF != s.HF || s2.ChromaHF == 0 {
		t.Fatalf("%+v %v", s2, err)
	}
	f = Frame{28, 80, tile(28, 80, [][]byte{{0}}), tile(14, 40, [][]byte{{129, 128, 130, 128, 132, 128}}), tile(14, 40, [][]byte{{128}})}
	s, err = Measure(f, nil)
	if err != nil || s.Sat != float32(7)/3 {
		t.Fatalf("%+v %v", s, err)
	}
}

func TestBadPlanesAndTinyFrames(t *testing.T) {
	t.Parallel()
	for _, f := range []Frame{{}, {Width: -1, Height: 3}, {Width: 1 << 30, Height: 1 << 30}, {Width: 2, Height: 2, Y: make([]byte, 4)}} {
		if _, err := Measure(f, nil); err == nil {
			t.Fatal("accepted bad planes")
		}
	}
	f := Frame{1, 1, []byte{3}, []byte{128}, []byte{128}}
	if _, err := Measure(f, []byte{1, 2}); err == nil {
		t.Fatal("bad previous")
	}
	s, err := Measure(f, nil)
	if err != nil || s.HF != 0 || s.RowJit != 0 || s.LumaMean != 3 {
		t.Fatalf("%+v %v", s, err)
	}
}

func TestTraceEncoding(t *testing.T) {
	t.Parallel()
	l := NewLog(24, 80, 30000, 1001)
	d := 1.25
	Append(&l, 0, Stats{Mono: true})
	Append(&l, 33366, Stats{LumaMean: 42.123456, Sat: 5, DiffPrev: &d, ChromaBurst: &d, RowShift: &d})
	l.DurationUs = 66733
	f := traces.File{Kind: traces.KindPicture, Logs: []traces.Log{l}}
	var a, b bytes.Buffer
	if err := traces.Write(&a, f); err != nil {
		t.Fatal(err)
	}
	if err := traces.Write(&b, f); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a.Bytes(), b.Bytes()) {
		t.Fatal("nondeterministic trace")
	}
	got, err := traces.Read(&a)
	if err != nil {
		t.Fatal(err)
	}
	diff, _ := got.Logs[0].Column("diff_prev")
	if !reflect.DeepEqual(diff.Data, []int64{traces.Missing, 1250000}) {
		t.Fatal(diff)
	}
	shift, _ := got.Logs[0].Column("row_shift")
	if !reflect.DeepEqual(shift.Data, []int64{traces.Missing, 1250000}) {
		t.Fatal(shift)
	}
	burst, _ := got.Logs[0].Column("chroma_burst")
	if !reflect.DeepEqual(burst.Data, []int64{traces.Missing, 1250000}) {
		t.Fatal(burst)
	}
}
