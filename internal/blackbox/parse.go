package blackbox

import (
	"bufio"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

// UnreadableKey is the info key of a log that has no rows because it could not
// be read. Its note says why.
const UnreadableKey = "unreadable"

// badLog marks an error that belongs to one log's content, such as a cut
// header, as against one in reading the file.
type badLog struct{ error }

func (b badLog) Unwrap() error { return b.error }

// unreadable is the log kept for one the decoder wrote nothing usable for. It
// has no rows and a note, so the other logs of the file are still used.
func unreadable(index int, info map[string]string, why string) traces.Log {
	if info == nil {
		info = map[string]string{}
	}
	info[UnreadableKey] = "true"
	return traces.Log{Index: index, Info: info, Columns: []traces.Column{}, Notes: []string{why}}
}

// Decoded is one log as blackbox_decode wrote it. Headers and Events are
// optional.
type Decoded struct {
	Index   int
	CSV     io.Reader
	Headers io.Reader // the --save-headers file: "fieldname, fieldvalue" lines
	Events  io.Reader // the .event file, one JSON object per line
}

// spec maps one decoder column to one trace column.
type spec struct {
	src, name, unit string
	typ             traces.Type
	decimals        int
	label           bool // the column holds text, stored as an index into a list
}

// The decoder runs with --unit-rotation raw --unit-vbat V --unit-amperage A. On
// the firmware seen so far raw gyro is already in degrees per second. Voltage and
// current print two decimals; three are kept. Raw eRPM counts hundreds of
// electrical revolutions per minute, as the legacy scripts read it.
var specs = []spec{
	{src: "time (us)", name: "time_us", unit: "us", typ: traces.I64},
	{src: "rcCommand[3]", name: "rc_throttle", unit: "rc", typ: traces.I32},
	{src: "rcCommand[0]", name: "rc_roll", unit: "rc", typ: traces.I32},
	{src: "rcCommand[1]", name: "rc_pitch", unit: "rc", typ: traces.I32},
	{src: "rcCommand[2]", name: "rc_yaw", unit: "rc", typ: traces.I32},
	{src: "gyroADC[0]", name: "gyro_roll", unit: "raw", typ: traces.I32},
	{src: "gyroADC[1]", name: "gyro_pitch", unit: "raw", typ: traces.I32},
	{src: "gyroADC[2]", name: "gyro_yaw", unit: "raw", typ: traces.I32},
	{src: "accSmooth[0]", name: "acc_x", unit: "raw", typ: traces.I32},
	{src: "accSmooth[1]", name: "acc_y", unit: "raw", typ: traces.I32},
	{src: "accSmooth[2]", name: "acc_z", unit: "raw", typ: traces.I32},
	{src: "vbatLatest (V)", name: "vbat", unit: "V", typ: traces.I32, decimals: 3},
	{src: "amperageLatest (A)", name: "current", unit: "A", typ: traces.I32, decimals: 3},
	{src: "energyCumulative (mAh)", name: "energy", unit: "mAh", typ: traces.I32},
	{src: "rssi", name: "rssi", unit: "raw", typ: traces.I32},
	{src: "motor[0]", name: "motor_0", unit: "raw", typ: traces.I32},
	{src: "motor[1]", name: "motor_1", unit: "raw", typ: traces.I32},
	{src: "motor[2]", name: "motor_2", unit: "raw", typ: traces.I32},
	{src: "motor[3]", name: "motor_3", unit: "raw", typ: traces.I32},
	{src: "eRPM[0]", name: "erpm_0", unit: "100 erpm", typ: traces.I32},
	{src: "eRPM[1]", name: "erpm_1", unit: "100 erpm", typ: traces.I32},
	{src: "eRPM[2]", name: "erpm_2", unit: "100 erpm", typ: traces.I32},
	{src: "eRPM[3]", name: "erpm_3", unit: "100 erpm", typ: traces.I32},
	{src: "rxSignalReceived", name: "rx_signal", typ: traces.I32},
	{src: "flightModeFlags (flags)", name: "flags_raw", typ: traces.I32, label: true},
}

var revision = regexp.MustCompile(`^(\S+) (\S+)(?: \((\w+)\))?`)

// headerInfo is what Parse keeps of the log header.
type headerInfo struct {
	firmware string // "<type> <version>", the key of the mode tables
	info     map[string]string
}

func parseHeaders(r io.Reader) (headerInfo, error) {
	h := headerInfo{info: map[string]string{}}
	if r == nil {
		return h, nil
	}
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	cr.TrimLeadingSpace = true
	cr.LazyQuotes = true
	for {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return h, fmt.Errorf("log headers: %w", err)
		}
		if len(rec) < 2 {
			continue
		}
		name, value := strings.TrimSpace(rec[0]), strings.TrimSpace(rec[1])
		switch name {
		case "Firmware revision":
			if m := revision.FindStringSubmatch(value); m != nil {
				h.firmware = m[1] + " " + m[2]
				h.info["firmware"] = h.firmware
				if m[3] != "" {
					h.info["firmware_revision"] = m[3]
				}
			}
			if f := strings.Fields(value); len(f) > 0 {
				h.info["firmware_target"] = f[len(f)-1]
			}
		case "Firmware date":
			h.info["firmware_date"] = value
		case "Board information":
			if f := strings.Fields(value); len(f) > 0 {
				h.info["board"] = f[len(f)-1]
			}
		case "Craft name":
			h.info["craft_name"] = value
		case "motor_poles":
			// The motor's magnet poles, which turn eRPM into rotation (rung 7.1).
			// It is kept as the log wrote it, and nothing downstream assumes one.
			h.info["motor_poles"] = value
		case "thr_mid", "thr_expo", "thr_hover":
			// The throttle curve, which align puts the radio's stick through (3.1b).
			h.info[name] = value
		case "acc_1G":
			h.info["acc_1g"] = value
		case "vbatref":
			// The pack's voltage when the log began, in hundredths of a volt.
			h.info["vbat_ref"] = value
		case "vbatcellvoltage":
			// The least, warning and greatest cell voltage, in hundredths of a volt.
			h.info["vbat_cell_voltage"] = value
		}
	}
	return h, nil
}

// Parse turns one decoded log into traces. The flight_mode column is derived
// with the mode table for the log's firmware. A firmware without a table gets no
// flight_mode column and a note, and the raw labels stay in flags_raw.
func Parse(d Decoded) (traces.Log, error) {
	log, _, err := parseCounted(d)
	return log, err
}

// parseCounted is Parse that also returns the rows the decoder wrote: those kept and
// those skipped, as unreadable, cut or without a time. The decoder writes one
// row for each frame it counts, so it is this total, and not the rows kept,
// that must equal its count.
func parseCounted(d Decoded) (traces.Log, int, error) {
	hdr, err := parseHeaders(d.Headers)
	if err != nil {
		return traces.Log{}, 0, err
	}
	cr := csv.NewReader(bufio.NewReaderSize(d.CSV, 1<<16))
	cr.FieldsPerRecord = -1
	cr.TrimLeadingSpace = true
	cr.ReuseRecord = true
	cr.LazyQuotes = true
	head, err := cr.Read()
	if errors.Is(err, io.EOF) {
		// The decoder starts a CSV with its header line. A file without one is a
		// log whose own header was cut, so there is nothing to read from it.
		return unreadable(d.Index, hdr.info, "the decoder wrote an empty CSV, so the log has no rows"), 0, nil
	}
	if err != nil {
		return traces.Log{}, 0, badLog{fmt.Errorf("decoded csv header: %w", err)}
	}
	p, err := newParser(head)
	if err != nil {
		return traces.Log{}, 0, badLog{err}
	}
	if err = p.readRows(cr); err != nil {
		return traces.Log{}, 0, err
	}
	log := p.log(d.Index, hdr.info)
	if d.Events != nil {
		ev, err := readEvents(d.Events)
		if err != nil {
			return traces.Log{}, 0, err
		}
		log.Info["clean_end"] = strconv.FormatBool(ev.cleanEnd)
		keepSyncBeep(&log, ev)
	}
	if p.flags >= 0 {
		addModes(&log, hdr.firmware, p.flags)
	}
	return log, log.Rows + p.skipped + p.noClock, nil
}

// parser holds the columns being filled from a decoder CSV.
type parser struct {
	cols    []traces.Column
	at      []int // the CSV field of each column
	width   int   // fields in a whole row
	time    int   // index of the clock column
	flags   int   // index of flags_raw, or -1
	missing []string
	labels  map[string]int
	bad     []int
	skipped int
	noClock int // rows skipped for a time that could not be read
}

func newParser(head []string) (*parser, error) {
	pos := make(map[string]int, len(head))
	for i, h := range head {
		pos[strings.TrimSpace(h)] = i
	}
	if _, ok := pos["time (us)"]; !ok {
		return nil, errors.New(`decoded csv has no "time (us)" column`)
	}
	p := &parser{width: len(head), flags: -1, labels: map[string]int{}}
	for _, s := range specs {
		i, ok := pos[s.src]
		if !ok {
			p.missing = append(p.missing, s.src)
			continue
		}
		switch s.name {
		case "time_us":
			p.time = len(p.cols)
		case "flags_raw":
			p.flags = len(p.cols)
		}
		p.cols = append(p.cols, traces.Column{Name: s.name, Unit: s.unit, Type: s.typ, Decimals: s.decimals})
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
			p.skipped++ // a cut-off last line, as the legacy scripts did
			continue
		}
		// A row without a time has no place on any clock. Its other cells are not
		// worth keeping, and the time column is 64 bits wide, so a Missing there
		// would be a time of its own.
		if _, ok := number(strings.TrimSpace(rec[p.at[p.time]]), 0, traces.I64); !ok {
			p.noClock++
			continue
		}
		for ci := range p.cols {
			p.add(ci, strings.TrimSpace(rec[p.at[ci]]))
		}
	}
}

// add appends one cell to a column. A label goes in as an index into the
// column's list, in order of first appearance.
func (p *parser) add(ci int, cell string) {
	c := &p.cols[ci]
	if ci == p.flags {
		n, seen := p.labels[cell]
		if !seen {
			n = len(c.Strings)
			p.labels[cell] = n
			c.Strings = append(c.Strings, cell)
		}
		c.Data = append(c.Data, int64(n))
		return
	}
	v, ok := number(cell, c.Decimals, c.Type)
	if !ok {
		v = traces.Missing
		p.bad[ci]++
	}
	c.Data = append(c.Data, v)
}

func (p *parser) log(index int, info map[string]string) traces.Log {
	log := traces.Log{Index: index, Info: info, Columns: p.cols}
	log.Rows = len(p.cols[p.time].Data)
	if t := p.cols[p.time].Data; len(t) > 0 {
		log.DurationUs = t[len(t)-1] - t[0]
	}
	if len(p.missing) > 0 {
		log.Notes = append(log.Notes, "columns missing from the decoder output: "+strings.Join(p.missing, ", "))
	}
	if p.skipped > 0 {
		log.Notes = append(log.Notes, fmt.Sprintf("%d incomplete rows skipped", p.skipped))
	}
	if p.noClock > 0 {
		log.Notes = append(log.Notes, fmt.Sprintf("%d rows skipped because their time could not be read", p.noClock))
	}
	for ci, n := range p.bad {
		if n > 0 {
			log.Notes = append(log.Notes, fmt.Sprintf("column %s: %d unreadable cells", p.cols[ci].Name, n))
		}
	}
	if log.Rows == 0 {
		log.Notes = append(log.Notes, "no frames were logged")
	}
	return log
}

func number(cell string, decimals int, t traces.Type) (int64, bool) {
	if cell == "" {
		return 0, false
	}
	if decimals == 0 {
		if v, err := strconv.ParseInt(cell, 10, 64); err == nil {
			return v, inRange(v, t)
		}
	}
	f, err := strconv.ParseFloat(cell, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	// A float outside the int64 range converts to a value the architecture
	// picks, so the range is checked before the conversion. An overflow is an
	// unreadable cell, as for any other cell that is not a number.
	scaled := math.Round(f * math.Pow10(decimals))
	if scaled < -0x1p63 || scaled >= 0x1p63 {
		return 0, false
	}
	v := int64(scaled)
	return v, inRange(v, t)
}

func inRange(v int64, t traces.Type) bool {
	return t == traces.I64 || (v > math.MinInt32 && v <= math.MaxInt32)
}

// SyncBeepKey is the log's info key for the time of the "Sync beep" event, in
// microseconds on the FC's clock, as the decoder prints it. Betaflight writes the
// event when the craft arms, and the first frame comes about 160 ms later, since
// the logger waits before it writes its header. The arm is what the OSD flight
// timer counts from, so a reader that wants the arm must not take it from the first
// frame.
const SyncBeepKey = "sync_beep_us"

// The window, before the first frame, in which a sync beep is taken for the arm.
// Betaflight writes the first frame about 160 ms after it arms; an event outside
// this is not the arm of this log.
const (
	minArmGapUs = 50_000
	maxArmGapUs = 500_000
)

// keepSyncBeep keeps the arm in the log's info when it is a sane distance before
// the log's first frame, and says in the notes why it does not when it is not.
func keepSyncBeep(log *traces.Log, ev events) {
	tc, ok := log.Column("time_us")
	switch {
	case ev.syncBeep < 0:
		return
	case !ok || len(tc.Data) == 0:
		return
	}
	gap := tc.Data[0] - ev.syncBeep
	if gap < minArmGapUs || gap > maxArmGapUs {
		log.Notes = append(log.Notes, fmt.Sprintf("the Sync beep is %d ms before the first frame, outside %d to %d ms, so it is not kept as the arm", gap/1000, minArmGapUs/1000, maxArmGapUs/1000))
		return
	}
	log.Info[SyncBeepKey] = strconv.FormatInt(ev.syncBeep, 10)
}

// events is what the .event file says that a reader of the traces needs.
type events struct {
	cleanEnd bool
	syncBeep int64 // microseconds on the FC's clock, or -1 when the log has none
}

// readEvents reads the decoder's .event file, one JSON object a line.
func readEvents(r io.Reader) (events, error) {
	ev := events{syncBeep: -1}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 1<<16), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.Contains(line, `"Log clean end"`):
			ev.cleanEnd = true
		case strings.Contains(line, `"Sync beep"`) && ev.syncBeep < 0:
			// A line with no time is no arm: a missing time must not read as 0.
			var e struct {
				Time *int64 `json:"time"`
			}
			if json.Unmarshal([]byte(line), &e) == nil && e.Time != nil && *e.Time >= 0 {
				ev.syncBeep = *e.Time
			}
		}
	}
	return ev, sc.Err()
}
