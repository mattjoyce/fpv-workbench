// Package radiolog parses EdgeTX radio logs, the CSV files an ELRS radio writes
// while a model is on, into typed traces.
package radiolog

import (
	"bufio"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

type spec struct {
	src, name, unit string
	decimals        int
	label           bool
}

// The sensors and sticks kept. Link quality and power are the link sensors the
// matcher and the quality indices read; CH1 to CH4 are the sticks in AETR order
// as microsecond pulse widths, the form the legacy matcher compared with the
// blackbox rcCommand. Job version 2 added the signal to noise ratio, the
// downlink signal and the battery sensors, and the sensor names of the header.
// Version 3 adds transmitter SNR and RF mode.
var specs = []spec{
	{src: "1RSS(dBm)", name: "rss1", unit: "dBm"},
	{src: "RQly(%)", name: "rqly", unit: "%"},
	{src: "TQly(%)", name: "tqly", unit: "%"},
	{src: "TPWR(mW)", name: "tpwr", unit: "mW"},
	{src: "FM", name: "fm", label: true},
	// The link and battery sensors that the radio log fact (rung 3.3) summarises.
	// One decimal is what the radio writes for the volts and amps, three are kept.
	{src: "RSNR(dB)", name: "rsnr", unit: "dB"},
	{src: "TSNR(dB)", name: "tsnr", unit: "dB"},
	{src: "RFMD", name: "rfmd"},
	{src: "TRSS(dBm)", name: "trss", unit: "dBm"},
	{src: "RxBt(V)", name: "rxbt", unit: "V", decimals: 3},
	{src: "Curr(A)", name: "curr", unit: "A", decimals: 3},
	{src: "Capa(mAh)", name: "capa", unit: "mAh"},
	{src: "TxBat(V)", name: "txbat", unit: "V", decimals: 3},
	{src: "CH1(us)", name: "stick_roll", unit: "us"},
	{src: "CH2(us)", name: "stick_pitch", unit: "us"},
	{src: "CH3(us)", name: "stick_throttle", unit: "us"},
	{src: "CH4(us)", name: "stick_yaw", unit: "us"},
}

// bom is the UTF-8 byte order mark some exports start with.
const bom = "\xef\xbb\xbf"

// ErrNotRadioLog means the file lacks the Date and Time columns.
var ErrNotRadioLog = errors.New("not an EdgeTX radio log: no Date and Time columns")

// Parse reads one radio log. Its time_ms column is the radio's wall clock as
// written, read as if it were UTC, so a difference of two values is real elapsed
// time and no zone is guessed. The session's radio_utc_offset gives the zone.
func Parse(r io.Reader) (traces.Log, error) {
	cr := csv.NewReader(bufio.NewReaderSize(r, 1<<16))
	cr.FieldsPerRecord = -1
	cr.ReuseRecord = true
	cr.LazyQuotes = true
	head, err := cr.Read()
	if err != nil {
		return traces.Log{}, fmt.Errorf("radio log header: %w", err)
	}
	p, err := newParser(head)
	if err != nil {
		return traces.Log{}, err
	}
	if err = p.readRows(cr); err != nil {
		return traces.Log{}, err
	}
	return p.log()
}

// parser holds the columns being filled from a radio CSV.
type parser struct {
	cols      []traces.Column
	at        []int // the CSV field of each column; the clock has none
	width     int
	date, clk int
	missing   []string
	labels    map[string]int
	bad       []int
	skipped   int
	// sensors are the header's column names with their units cut off, in the
	// header's order: what the radio logged, as the log fact lists it.
	sensors []string
}

func newParser(head []string) (*parser, error) {
	pos := make(map[string]int, len(head))
	for i, h := range head {
		pos[strings.TrimSpace(strings.TrimPrefix(h, bom))] = i
	}
	di, dok := pos["Date"]
	ti, tok := pos["Time"]
	if !dok || !tok {
		return nil, ErrNotRadioLog
	}
	p := &parser{width: len(head), date: di, clk: ti, labels: map[string]int{}}
	for _, h := range head {
		h = strings.TrimSpace(strings.TrimPrefix(h, bom))
		if h != "Date" && h != "Time" {
			name, _, _ := strings.Cut(h, "(")
			p.sensors = append(p.sensors, name)
		}
	}
	p.cols = []traces.Column{{Name: "time_ms", Unit: "ms", Type: traces.I64}}
	p.at = []int{-1}
	for _, s := range specs {
		i, ok := pos[s.src]
		if !ok {
			p.missing = append(p.missing, s.src)
			continue
		}
		p.cols = append(p.cols, traces.Column{Name: s.name, Unit: s.unit, Type: traces.I32, Decimals: s.decimals})
		p.at = append(p.at, i)
	}
	p.bad = make([]int, len(p.cols))
	return p, nil
}

func (p *parser) readRows(cr *csv.Reader) error {
	for {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			return nil
		}
		var pe *csv.ParseError
		if errors.As(err, &pe) {
			p.skipped++
			continue
		}
		if err != nil {
			return err
		}
		if len(rec) != p.width {
			p.skipped++
			continue
		}
		t, ok := wallClock(rec[p.date], rec[p.clk])
		if !ok {
			p.skipped++
			continue
		}
		p.cols[0].Data = append(p.cols[0].Data, t.UnixMilli())
		for ci := 1; ci < len(p.cols); ci++ {
			p.add(ci, strings.TrimSpace(rec[p.at[ci]]))
		}
	}
}

func (p *parser) add(ci int, cell string) {
	c := &p.cols[ci]
	if specFor(c.Name).label {
		n, seen := p.labels[cell]
		if !seen {
			n = len(c.Strings)
			p.labels[cell] = n
			c.Strings = append(c.Strings, cell)
		}
		c.Data = append(c.Data, int64(n))
		return
	}
	v, ok := integer(cell, c.Decimals)
	if !ok {
		v = traces.Missing
		p.bad[ci]++
	}
	c.Data = append(c.Data, v)
}

func (p *parser) log() (traces.Log, error) {
	log := traces.Log{Index: 1, Columns: p.cols, Info: map[string]string{}, Rows: len(p.cols[0].Data)}
	if log.Rows == 0 {
		return traces.Log{}, errors.New("radio log has no readable rows")
	}
	t := p.cols[0].Data
	log.DurationUs = (t[len(t)-1] - t[0]) * 1000
	log.Info["start"] = time.UnixMilli(t[0]).UTC().Format("2006-01-02T15:04:05.000")
	log.Info["end"] = time.UnixMilli(t[len(t)-1]).UTC().Format("2006-01-02T15:04:05.000")
	log.Info["sensors"] = strings.Join(p.sensors, ",")
	if i := slices.IndexFunc(p.cols, func(c traces.Column) bool { return c.Name == "fm" }); i >= 0 {
		modes := slices.Clone(p.cols[i].Strings)
		slices.Sort(modes)
		log.Info["flight_modes"] = strings.Join(modes, ",")
	}
	if len(p.missing) > 0 {
		log.Notes = append(log.Notes, "columns missing from the radio log: "+strings.Join(p.missing, ", "))
	}
	if p.skipped > 0 {
		log.Notes = append(log.Notes, fmt.Sprintf("%d unreadable rows skipped", p.skipped))
	}
	for ci, n := range p.bad {
		if n > 0 {
			log.Notes = append(log.Notes, fmt.Sprintf("column %s: %d unreadable cells", p.cols[ci].Name, n))
		}
	}
	return log, nil
}

func specFor(name string) spec {
	for _, s := range specs {
		if s.name == name {
			return s
		}
	}
	return spec{}
}

func wallClock(date, clock string) (time.Time, bool) {
	s := strings.TrimSpace(date) + " " + strings.TrimSpace(clock)
	for _, layout := range []string{"2006-01-02 15:04:05.000", "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// integer reads a cell as a whole number of the column's unit, a thousandth for
// three decimals, and rounds what has more digits.
func integer(cell string, decimals int) (int64, bool) {
	if decimals == 0 {
		if v, err := strconv.ParseInt(cell, 10, 32); err == nil {
			return v, v != traces.Missing
		}
	}
	f, err := strconv.ParseFloat(cell, 64)
	f *= math.Pow10(decimals)
	if err != nil || math.IsNaN(f) || math.Abs(f) > math.MaxInt32 {
		return 0, false
	}
	return int64(math.Round(f)), true
}
