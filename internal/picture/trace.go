package picture

import (
	"fmt"
	"math"
	"strconv"

	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

// NewLog starts a full-rate picture trace. Measures have six decimal places in
// code values; mono is 0 or 1 and the first diff_prev is Missing.
func NewLog(width, height, fpsNum, fpsDen int) traces.Log {
	l := traces.Log{Index: 1, Info: map[string]string{
		"measure_version": Version,
		"width":           strconv.Itoa(width), "height": strconv.Itoa(height),
		"fps": fmt.Sprintf("%d/%d", fpsNum, fpsDen),
	}, Columns: []traces.Column{{Name: "time_us", Unit: "us", Type: traces.I64}}}
	for _, name := range []string{"luma_mean", "luma_sd", "sat", "hf", "mono", "hf_exc", "chroma_hf", "rowjit", "diff_prev", "band_rowjit", "band_chroma_hf", "chroma_burst", "row_shift"} {
		c := traces.Column{Name: name, Unit: "code", Type: traces.I32, Decimals: 6}
		if name == "mono" {
			c.Unit, c.Decimals = "", 0
		}
		l.Columns = append(l.Columns, c)
	}
	return l
}

// Append adds one frame's measurements at its clip time, in microseconds.
func Append(l *traces.Log, timeUs int64, s Stats) {
	mono, diff := 0.0, int64(traces.Missing)
	if s.Mono {
		mono = 1
	}
	if s.DiffPrev != nil {
		diff = int64(math.Round(*s.DiffPrev * 1e6))
	}
	values := []float64{s.LumaMean, s.LumaSD, float64(s.Sat), float64(s.HF), mono, s.HFExc, s.ChromaHF, s.RowJit}
	l.Columns[0].Data = append(l.Columns[0].Data, timeUs)
	for i, v := range values {
		c := &l.Columns[i+1]
		c.Data = append(c.Data, int64(math.Round(v*math.Pow10(c.Decimals))))
	}
	l.Columns[9].Data = append(l.Columns[9].Data, diff)
	for i, v := range []float64{s.BandRowJit, s.BandChromaHF} {
		l.Columns[10+i].Data = append(l.Columns[10+i].Data, int64(math.Round(v*1e6)))
	}
	burst := int64(traces.Missing)
	if s.ChromaBurst != nil {
		burst = int64(math.Round(*s.ChromaBurst * 1e6))
	}
	l.Columns[12].Data = append(l.Columns[12].Data, burst)
	shift := int64(traces.Missing)
	if s.RowShift != nil {
		shift = int64(math.Round(*s.RowShift * 1e6))
	}
	l.Columns[13].Data = append(l.Columns[13].Data, shift)
	l.Rows++
}
