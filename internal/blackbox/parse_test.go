package blackbox

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/testutil/fakedecoder"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

const alpha = "Betaflight 2026.6.0-alpha (abcdef012) TESTTARGET"

func parse(t *testing.T, csv, headers, events string) traces.Log {
	t.Helper()
	d := Decoded{Index: 1, CSV: strings.NewReader(csv)}
	if headers != "" {
		d.Headers = strings.NewReader(headers)
	}
	if events != "" {
		d.Events = strings.NewReader(events)
	}
	l, err := Parse(d)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func col(t *testing.T, l traces.Log, name string) traces.Column {
	t.Helper()
	c, ok := l.Column(name)
	if !ok {
		t.Fatalf("no column %s in %v", name, l.Columns)
	}
	return c
}

func TestParseTypedTraces(t *testing.T) {
	t.Parallel()
	label := func(i int) string {
		return [...]string{"0", "ANGLE_MODE", "ANGLE_MODE|HORIZON_MODE", "ANGLE_MODE|MAG"}[i%4]
	}
	l := parse(t, fakedecoder.CSV(8, label), fakedecoder.Headers(alpha), `{"name":"Log clean end", "time":1}`+"\n")
	if l.Rows != 8 || l.DurationUs != 7*5000 {
		t.Fatalf("rows %d, duration %d us", l.Rows, l.DurationUs)
	}
	if got := col(t, l, "time_us").Data[1]; got != 1_005_000 {
		t.Fatalf("time %d", got)
	}
	if got := col(t, l, "rc_throttle").Data[3]; got != 1003 {
		t.Fatalf("throttle %d", got)
	}
	vbat := col(t, l, "vbat")
	if vbat.Decimals != 3 || vbat.Data[0] != 3800 {
		t.Fatalf("vbat %+v", vbat)
	}
	if got := col(t, l, "erpm_3").Data[0]; got != 8 {
		t.Fatalf("erpm %d", got)
	}
	for _, name := range []string{"gyro_roll", "acc_z", "current", "motor_0", "rx_signal", "energy", "rssi", "rc_roll", "rc_pitch", "rc_yaw"} {
		col(t, l, name)
	}
	mode := col(t, l, "flight_mode")
	if !slices.Equal(mode.Data, []int64{Disarmed, Acro, Angle, Horizon, Disarmed, Acro, Angle, Horizon}) || !slices.Equal(mode.Strings, ModeNames) {
		t.Fatalf("modes %v", mode.Data)
	}
	if raw := col(t, l, "flags_raw"); len(raw.Strings) != 4 || raw.Strings[raw.Data[2]] != "ANGLE_MODE|HORIZON_MODE" {
		t.Fatalf("raw labels %+v", raw)
	}
	want := map[string]string{
		"firmware": "Betaflight 2026.6.0-alpha", "firmware_revision": "abcdef012", "firmware_target": "TESTTARGET",
		"board": "TESTBOARD", "craft_name": "TEST CRAFT", "acc_1g": "2048", "flight_modes": "angle,horizon,acro", "clean_end": "true",
		"firmware_date": "Jan  1 2026 00:00:00", "vbat_ref": "421", "vbat_cell_voltage": "330,360,440",
	}
	for k, v := range want {
		if l.Info[k] != v {
			t.Errorf("info %s = %q, want %q", k, l.Info[k], v)
		}
	}
	if len(l.Notes) != 0 {
		t.Fatalf("notes %v", l.Notes)
	}
}

func TestUnknownFirmwareIsReportedNotGuessed(t *testing.T) {
	t.Parallel()
	for name, headers := range map[string]string{
		"another version": fakedecoder.Headers("Betaflight 4.5.1 (abc123456) TESTTARGET"),
		"no headers":      "",
	} {
		l := parse(t, fakedecoder.CSV(3, func(int) string { return "ANGLE_MODE" }), headers, "")
		if _, ok := l.Column("flight_mode"); ok {
			t.Errorf("%s: a flight_mode was derived", name)
		}
		if _, ok := l.Info["flight_modes"]; ok {
			t.Errorf("%s: flight_modes were listed", name)
		}
		if len(l.Notes) != 1 || !strings.Contains(l.Notes[0], "not in the mode table") {
			t.Errorf("%s: notes %v", name, l.Notes)
		}
		if raw := col(t, l, "flags_raw"); raw.Strings[0] != "ANGLE_MODE" {
			t.Errorf("%s: raw labels lost", name)
		}
	}
}

func TestUnmappedLabelsAreNoted(t *testing.T) {
	t.Parallel()
	l := parse(t, fakedecoder.CSV(2, func(int) string { return "ANGLE_MODE|BARO|FAILSAFE_MODE" }), fakedecoder.Headers(alpha), "")
	if len(l.Notes) != 1 || !strings.Contains(l.Notes[0], "BARO, FAILSAFE_MODE") {
		t.Fatalf("notes %v", l.Notes)
	}
	if got := col(t, l, "flight_mode").Data; !slices.Equal(got, []int64{Acro, Acro}) {
		t.Fatalf("modes %v", got)
	}
}

func TestRowsThatAreNotWholeAreSkipped(t *testing.T) {
	t.Parallel()
	csv := fakedecoder.CSV(5, func(int) string { return "0" })
	csv = strings.TrimSuffix(csv, "\n")
	csv = csv[:strings.LastIndex(csv, ",")] // the decoder was cut off mid-line
	l := parse(t, csv, fakedecoder.Headers(alpha), "")
	if l.Rows != 4 || !slices.Contains(l.Notes, "1 incomplete rows skipped") {
		t.Fatalf("rows %d, notes %v", l.Rows, l.Notes)
	}
}

func TestMissingColumnsAndBadCellsAreNoted(t *testing.T) {
	t.Parallel()
	csv := "loopIteration, time (us), rcCommand[3], vbatLatest (V), flightModeFlags (flags)\n0, 100, 1000, 3.80, 0\n1, 300, x, 3.81, 0\n"
	l := parse(t, csv, fakedecoder.Headers(alpha), "")
	if l.Rows != 2 || l.DurationUs != 200 {
		t.Fatalf("rows %d, duration %d", l.Rows, l.DurationUs)
	}
	if got := col(t, l, "rc_throttle").Data; got[0] != 1000 || got[1] != traces.Missing {
		t.Fatalf("throttle %v", got)
	}
	var missing, bad bool
	for _, n := range l.Notes {
		missing = missing || strings.HasPrefix(n, "columns missing from the decoder output: ") && strings.Contains(n, "gyroADC[0]")
		bad = bad || n == "column rc_throttle: 1 unreadable cells"
	}
	if !missing || !bad {
		t.Fatalf("notes %v", l.Notes)
	}
}

func TestHeaderOnlyLog(t *testing.T) {
	t.Parallel()
	l := parse(t, strings.Join(fakedecoder.Columns, ", ")+"\n", fakedecoder.Headers(alpha), "")
	if l.Rows != 0 || l.DurationUs != 0 || !slices.Contains(l.Notes, "no frames were logged") {
		t.Fatalf("%+v", l)
	}
}

func TestCleanEndFalseWithoutTheEvent(t *testing.T) {
	t.Parallel()
	l := parse(t, fakedecoder.CSV(2, func(int) string { return "0" }), fakedecoder.Headers(alpha), `{"name":"Sync beep", "time":1}`+"\n")
	if l.Info["clean_end"] != "false" {
		t.Fatalf("info %v", l.Info)
	}
}

func TestParseRefusesWhatIsNotADecoderCSV(t *testing.T) {
	t.Parallel()
	_, err := Parse(Decoded{CSV: strings.NewReader("a, b\n1, 2\n")})
	var bad badLog
	if !errors.As(err, &bad) {
		t.Errorf("a CSV with no clock gave %v", err)
	}
}

func TestARowWithAnUnreadableTimeIsSkippedAndCounted(t *testing.T) {
	t.Parallel()
	// Lines are the header and four rows with times 1000000, 1005000, 1010000 and
	// 1015000. The second row gets a time that is not a number and the third none.
	lines := strings.SplitAfter(fakedecoder.CSV(4, func(int) string { return "0" }), "\n")
	lines[2] = strings.Replace(lines[2], "1005000", "12x4", 1)
	lines[3] = strings.Replace(lines[3], "1010000", "", 1)
	l := parse(t, strings.Join(lines, ""), "", "")
	tm := col(t, l, "time_us")
	if l.Rows != 2 || !slices.Equal(tm.Data, []int64{1_000_000, 1_015_000}) {
		t.Fatalf("rows %d, times %v", l.Rows, tm.Data)
	}
	if !slices.Contains(l.Notes, "2 rows skipped because their time could not be read") {
		t.Fatalf("notes %v", l.Notes)
	}
	if l.DurationUs != 15000 {
		t.Fatalf("duration %d", l.DurationUs)
	}
}

func TestAnEmptyCSVIsALogWithNoRows(t *testing.T) {
	t.Parallel()
	l, err := Parse(Decoded{Index: 4, CSV: strings.NewReader(""), Headers: strings.NewReader(fakedecoder.Headers(alpha))})
	if err != nil {
		t.Fatal(err)
	}
	if l.Index != 4 || l.Rows != 0 || l.DurationUs != 0 || l.Info[UnreadableKey] != "true" || l.Info["firmware"] != "Betaflight 2026.6.0-alpha" || len(l.Notes) != 1 {
		t.Fatalf("%+v", l)
	}
}

func TestTheSyncBeepIsKeptAsTheArmOnlyWhenItIsASaneDistanceBeforeTheFirstFrame(t *testing.T) {
	t.Parallel()
	csv := fakedecoder.CSV(2, func(int) string { return "0" }) // the first frame is at 1,000,000 us
	end := `{"name":"Log clean end", "time":1}` + "\n"
	for name, c := range map[string]struct {
		events string
		kept   string // the beep as kept, or "" for none
		note   bool
	}{
		"the first beep, 160 ms before": {`{"name":"Sync beep", "time":840000}` + "\n" + `{"name":"Sync beep", "time":900000}` + "\n" + end, "840000", false},
		"a beep with no time":           {`{"name":"Sync beep"}` + "\n" + end, "", false},
		"a beep a minute before":        {`{"name":"Sync beep", "time":-1}` + "\n" + `{"name":"Sync beep", "time":100}` + "\n" + end, "", true},
		"a beep after the first frame":  {`{"name":"Sync beep", "time":1100000}` + "\n" + end, "", true},
		"a beep 10 ms before the frame": {`{"name":"Sync beep", "time":990000}` + "\n" + end, "", true},
		"no beep at all":                {end, "", false},
	} {
		l := parse(t, csv, fakedecoder.Headers(alpha), c.events)
		got, has := l.Info[SyncBeepKey]
		if got != c.kept || has != (c.kept != "") {
			t.Errorf("%s: info %v", name, l.Info)
		}
		if noted := slices.ContainsFunc(l.Notes, func(n string) bool { return strings.Contains(n, "Sync beep") }); noted != c.note {
			t.Errorf("%s: notes %v", name, l.Notes)
		}
		if l.Info["clean_end"] != "true" {
			t.Errorf("%s: clean end lost: %v", name, l.Info)
		}
	}
}

// A float outside the int64 range has no value: the conversion would give
// whatever the architecture does, MinInt64 on amd64 and MaxInt64 on arm64. Such a
// cell is unreadable, so a time cell makes the row skipped and another cell is
// Missing, the same on every machine.
func TestACellOutsideInt64IsUnreadable(t *testing.T) {
	t.Parallel()
	for _, cell := range []string{"1e20", "-1e20", "1e308", "9223372036854775808", "9223372036854775807.5"} {
		if v, ok := number(cell, 0, traces.I64); ok {
			t.Errorf("number(%q) read %d", cell, v)
		}
	}
	if v, ok := number("-9223372036854775808", 0, traces.I64); !ok || v != -1<<63 {
		t.Errorf("the smallest int64 read %d, %v", v, ok)
	}
	if v, ok := number("1e18", 0, traces.I64); !ok || v != 1e18 {
		t.Errorf("1e18 read %d, %v", v, ok)
	}
	if _, ok := number("1e300", 3, traces.I32); ok {
		t.Error("a scaled overflow was read")
	}

	lines := strings.SplitAfter(fakedecoder.CSV(4, func(int) string { return "0" }), "\n")
	lines[2] = strings.Replace(lines[2], "1005000", "1e20", 1)
	l := parse(t, strings.Join(lines, ""), "", "")
	if tm := col(t, l, "time_us"); l.Rows != 3 || !slices.Equal(tm.Data, []int64{1_000_000, 1_010_000, 1_015_000}) {
		t.Fatalf("rows %d, times %v", l.Rows, tm.Data)
	}
	if !slices.Contains(l.Notes, "1 rows skipped because their time could not be read") {
		t.Fatalf("notes %v", l.Notes)
	}
}

// The motor's poles turn eRPM into rotation, so a log keeps what its header says
// of them, and a header with none keeps none: the fit of a recording to the
// motors' tone assumes no count (rung 7.1).
func TestMotorPolesAreKeptAsTheHeaderSaysAndNeverAssumed(t *testing.T) {
	t.Parallel()
	csv := fakedecoder.CSV(3, func(int) string { return "ANGLE_MODE" })
	with := parse(t, csv, fakedecoder.Headers(alpha)+"motor_poles,\"12\"\ndshot_bidir,\"1\"\n", "")
	if got := with.Info["motor_poles"]; got != "12" {
		t.Fatalf("motor_poles %q", got)
	}
	without := parse(t, csv, fakedecoder.Headers(alpha), "")
	if v, ok := without.Info["motor_poles"]; ok {
		t.Fatalf("a header with no poles was given %q", v)
	}
	odd := parse(t, csv, fakedecoder.Headers(alpha)+"motor_poles,\"14\"\n", "")
	if odd.Info["motor_poles"] != "14" {
		t.Fatalf("motor_poles %q", odd.Info["motor_poles"])
	}
}

func TestParseKeepsTheThrottleCurve(t *testing.T) {
	t.Parallel()
	l := parse(t, fakedecoder.CSV(3, func(int) string { return "ANGLE_MODE" }), "\"thr_mid\", 44\n\"thr_expo\", 35\n\"thr_hover\", 35\n", "")
	for key, want := range map[string]string{"thr_mid": "44", "thr_expo": "35", "thr_hover": "35"} {
		if l.Info[key] != want {
			t.Errorf("%s = %q, want %q", key, l.Info[key], want)
		}
	}
}
