package quality

import (
	"testing"

	picturestats "github.com/mattjoyce/fpv-workbench/internal/picture"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

func TestPictureClipMatchClock(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		times []int64
		match []int64
		want  []*float64
	}{
		{"pair belongs to later frame", []int64{0, 33366}, []int64{10, 900}, []*float64{nil, number(0.01), number(0.9)}},
		{"missing pair", []int64{33366}, []int64{10}, []*float64{nil, nil, number(0.01)}},
		{"missing cell", []int64{0}, []int64{traces.Missing}, []*float64{nil, nil, nil}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := picturestats.NewLog(720, 480, 30000, 1001)
			for i := range 3 {
				picturestats.Append(&p, int64(i)*1001000000/30000, picturestats.Stats{LumaMean: 100, LumaSD: 30, Sat: 20})
			}
			m := traces.Log{Columns: []traces.Column{{Name: "time_us", Data: tc.times}, {Name: "quality", Decimals: 3, Data: tc.match}}}
			c, err := PictureClip("c", p, &m)
			if err != nil {
				t.Fatal(err)
			}
			for i, f := range c.Frames {
				w := tc.want[i]
				if (w == nil) != (f.Match == nil) || w != nil && *f.Match != *w {
					t.Fatalf("frame %d match %v want %v", i, f.Match, w)
				}
			}
		})
	}
}

func TestPictureClipRejectsAbsentRegionalEvidence(t *testing.T) {
	t.Parallel()
	for _, missing := range []bool{false, true} {
		p := picturestats.NewLog(720, 480, 60, 1)
		picturestats.Append(&p, 0, picturestats.Stats{LumaMean: 100, LumaSD: 30})
		if missing {
			col, _ := p.Column("band_chroma_hf")
			col.Data[0] = traces.Missing
		} else {
			p.Columns = p.Columns[:len(p.Columns)-1]
		}
		if _, err := PictureClip("c", p, nil); err == nil {
			t.Fatal("stale or missing regional evidence became zero")
		}
	}
}
