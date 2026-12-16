package serve

import (
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/anam"
	"github.com/mattjoyce/fpv-workbench/internal/blackbox"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

const bbHeader = "time (us),rcCommand[0],rcCommand[1],rcCommand[2],rcCommand[3],vbatLatest (V),amperageLatest (A),accSmooth[0],accSmooth[1],accSmooth[2],gyroADC[0],gyroADC[1],gyroADC[2],motor[0],motor[1],motor[2],motor[3]\n"

// bbRow writes one decoded row with a clock, volts, amps and the z accelerometer.
func bbRow(us int, volts, amps string, az int) string {
	return fmt.Sprintf("%d,1,2,-3,1000,%s,%s,0,0,%d,1,2,3,100,101,102,103\n", us, volts, amps, az)
}
func parseBB(t *testing.T, rows ...string) traces.Log {
	t.Helper()
	l, err := blackbox.Parse(blackbox.Decoded{Index: 1, CSV: strings.NewReader(bbHeader + strings.Join(rows, ""))})
	if err != nil {
		t.Fatal(err)
	}
	return l
}
func thin(t *testing.T, l traces.Log) map[string]any {
	t.Helper()
	out, err := thinBlackbox("bb:test", "2026-01-02T10:00:00+11:00", l)
	if err != nil {
		t.Fatal(err)
	}
	return out
}
func floats(t *testing.T, out map[string]any, key string) []float64 {
	t.Helper()
	v, ok := out[key].([]float64)
	if !ok {
		t.Fatalf("%s is %T", key, out[key])
	}
	return v
}

func TestBlackboxBinReportsThePeakG(t *testing.T) {
	t.Parallel()
	// One 40 ms bin. The strongest reading comes first and the last is weak.
	l := parseBB(t, bbRow(1000000, "4.00", "2.00", 2048), bbRow(1001000, "4.00", "2.00", 4096), bbRow(1002000, "4.00", "2.00", 1024))
	out := thin(t, l)
	if got := floats(t, out, "g"); !slices.Equal(got, []float64{2}) {
		t.Fatalf("g = %v, want the peak 2, not the last value 0.5", got)
	}
}

func TestBlackboxSkipsRowsWithMissingOrNonNumericCells(t *testing.T) {
	t.Parallel()
	l := parseBB(t,
		bbRow(500000, "bad", "2.00", 2048), // before the first usable row, so it must not start the bins
		bbRow(1000000, "4.00", "2.00", 2048),
		bbRow(1001000, "oops", "2.00", 2048),
		bbRow(1002000, "4.20", "", 2048),
		bbRow(1003000, "4.20", "2.00", 2048),
		bbRow(1040000, "3.00", "1.00", 2048),
	)
	missing := 0
	for _, c := range l.Columns {
		for _, v := range c.Data {
			if v == traces.Missing {
				missing++
			}
		}
	}
	if missing < 3 {
		t.Fatalf("the parser kept %d missing cells, so the test does not exercise them", missing)
	}
	out := thin(t, l)
	if got, want := floats(t, out, "v"), []float64{4.1, 3}; !slices.Equal(got, want) {
		t.Fatalf("v = %v, want %v", got, want)
	}
	// The first usable row starts bin zero at the fact's exact start time.
	wantStart := float64(time.Date(2026, 1, 1, 23, 0, 0, 0, time.UTC).Unix())
	if got := floats(t, out, "t"); len(got) != 2 || got[0] != wantStart || math.Abs(got[1]-got[0]-0.04) > 0.0001 {
		t.Fatalf("t = %v", got)
	}
}

func TestBlackboxRoundsLikePython(t *testing.T) {
	t.Parallel()
	// Each value is an exact decimal of three places. Python rounds the stored
	// binary value, so a tie is decided by the digits math.Round(x*100) has lost.
	col := func(name string, decimals int, data ...int64) traces.Column {
		return traces.Column{Name: name, Type: traces.I32, Decimals: decimals, Data: data}
	}
	rows := 3
	zero := []int64{0, 0, 0}
	l := traces.Log{Index: 1, Rows: rows, Columns: []traces.Column{
		col("time_us", 0, 0, 100000, 200000),
		col("rc_throttle", 1, 25, 35, 45), col("rc_roll", 0, zero...), col("rc_pitch", 0, zero...), col("rc_yaw", 0, zero...),
		col("vbat", 3, 1115, 2675, 4285), col("current", 3, 1005, 1125, 2005),
		col("acc_x", 0, zero...), col("acc_y", 0, zero...), col("acc_z", 0, zero...),
		col("gyro_roll", 0, zero...), col("gyro_pitch", 0, zero...), col("gyro_yaw", 0, zero...),
		col("motor_0", 0, zero...), col("motor_1", 0, zero...), col("motor_2", 0, zero...), col("motor_3", 0, zero...),
	}}
	out := thin(t, l)
	// Python: round(1.115, 2) 1.11, round(2.675, 2) 2.67, round(4.285, 2) 4.29.
	if got, want := floats(t, out, "v"), []float64{1.11, 2.67, 4.29}; !slices.Equal(got, want) {
		t.Fatalf("v = %v, want %v", got, want)
	}
	// Python: round(1.005, 2) 1.0, round(1.125, 2) 1.12, round(2.005, 2) 2.0.
	if got, want := floats(t, out, "a"), []float64{1, 1.12, 2}; !slices.Equal(got, want) {
		t.Fatalf("a = %v, want %v", got, want)
	}
	// Python rounds a half to the even neighbour: 2.5 to 2, 3.5 to 4, 4.5 to 4.
	if got, want := floats(t, out, "thr"), []float64{2, 4, 4}; !slices.Equal(got, want) {
		t.Fatalf("thr = %v, want %v", got, want)
	}
	for _, v := range floats(t, out, "g") {
		if math.IsNaN(v) {
			t.Fatal("g is NaN")
		}
	}
}

func snapshotOf(t *testing.T, facts map[string][]string) *Snapshot {
	t.Helper()
	all := anam.Facets{W: 1}
	for typ, raws := range facts {
		for _, raw := range raws {
			all.Entries = append(all.Entries, entry(typ, raw))
		}
	}
	s, err := buildSnapshot(all, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func ids(v any) []string {
	out := []string{}
	for _, o := range v.([]map[string]any) {
		out = append(out, o["id"].(string))
	}
	slices.Sort(out)
	return out
}
func yes(fact) (bool, error) { return true, nil }

func TestRadioWindowAndContextMatchPython(t *testing.T) {
	t.Parallel()
	radio := func(id, at, context string) string {
		return fmt.Sprintf(`{"id":%q,"at":%q%s}`, id, at, context)
	}
	// Whole minutes keep the offsets readable: the session runs 10:00 to 10:10.
	facts := map[string][]string{
		typeSession: {`{"id":"session:w","at":"2026-01-02T10:00:00+11:00","ended_at":"2026-01-02T10:10:00+11:00"}`,
			`{"id":"session:open","at":"2026-01-02T12:00:00+11:00"}`},
		typeRadio: {
			radio("tx:before-out", "2026-01-02T09:49:59+11:00", ""), radio("tx:before-in", "2026-01-02T09:50:01+11:00", ""),
			radio("tx:after-in", "2026-01-02T10:19:59+11:00", ""), radio("tx:after-out", "2026-01-02T10:20:01+11:00", ""),
			radio("tx:flight", "2026-01-02T10:05:00+11:00", `,"context":"flight"`),
			radio("tx:null", "2026-01-02T10:05:00+11:00", `,"context":null`),
			radio("tx:bench", "2026-01-02T10:05:00+11:00", `,"context":"bench"`),
			// Without ended_at the window closes 600 s after at.
			radio("tx:open-in", "2026-01-02T12:09:59+11:00", ""), radio("tx:open-out", "2026-01-02T12:10:01+11:00", ""),
		},
	}
	s := snapshotOf(t, facts)
	got, err := bundle(s, "session:w", yes)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"tx:after-in", "tx:before-in", "tx:flight"}; !reflect.DeepEqual(ids(got["radio"]), want) {
		t.Fatalf("radio = %v, want %v", ids(got["radio"]), want)
	}
	got, err = bundle(s, "session:open", yes)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"tx:open-in"}; !reflect.DeepEqual(ids(got["radio"]), want) {
		t.Fatalf("radio without ended_at = %v, want %v", ids(got["radio"]), want)
	}
}

func TestRepeatedSessionIDTakesTheLastPayload(t *testing.T) {
	t.Parallel()
	s := snapshotOf(t, map[string][]string{
		typeSession: {`{"id":"session:dup","title":"first","at":"2026-01-02T10:00:00+11:00","site_id":"site:a"}`,
			`{"id":"session:dup","title":"last","at":"2026-01-02T10:00:00+11:00","site_id":"site:b"}`},
		typeSite: {`{"id":"site:a","name":"A"}`, `{"id":"site:b","name":"B"}`},
	})
	got, err := bundle(s, "session:dup", yes)
	if err != nil {
		t.Fatal(err)
	}
	session := got["session"].(map[string]any)
	site := got["site"].(map[string]any)
	if session["title"] != "last" || site["name"] != "B" {
		t.Fatalf("bundle used %v and %v", session["title"], site["name"])
	}
}

func TestRecordingInTheSessionAndItsFlightIsListedOnce(t *testing.T) {
	t.Parallel()
	s := snapshotOf(t, map[string][]string{
		typeSession: {`{"id":"session:r","at":"2026-01-02T10:00:00+11:00"}`, `{"id":"session:other","at":"2026-01-03T10:00:00+11:00"}`},
		typeFlight:  {`{"id":"flight:r","session_id":"session:r","at":"2026-01-02T10:00:00+11:00","recordings":[{"recording_id":"rec:aaaaaaaaaaaa"},{"recording_id":"rec:bbbbbbbbbbbb"}]}`},
		typeRecording: {
			`{"id":"rec:aaaaaaaaaaaa","session_id":"session:r","at":"2026-01-02T10:00:00+11:00"}`,
			// Another session's clip that this flight names comes in once.
			`{"id":"rec:bbbbbbbbbbbb","session_id":"session:other","at":"2026-01-02T10:00:01+11:00"}`,
		},
	})
	got, err := bundle(s, "session:r", yes)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"rec:aaaaaaaaaaaa", "rec:bbbbbbbbbbbb"}; !reflect.DeepEqual(ids(got["recordings"]), want) {
		t.Fatalf("recordings = %v, want %v", ids(got["recordings"]), want)
	}
}

func TestSiteMarkersAreReadOnlyInsideTheDataRoot(t *testing.T) {
	t.Parallel()
	for _, escape := range []bool{false, true} {
		t.Run(fmt.Sprint("symlink out ", escape), func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			root, outside := filepath.Join(dir, "root"), filepath.Join(dir, "outside")
			evidence := filepath.Join(root, "flights", "2026-01-02-test", "evidence")
			for _, d := range []string{evidence, outside} {
				if err := os.MkdirAll(d, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			marker := filepath.Join(evidence, "site_markers.json")
			if escape {
				secret := filepath.Join(outside, "secret.json")
				if err := os.WriteFile(secret, []byte(`{"leak":true}`), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(secret, marker); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(marker, []byte(`{"gate":1}`), 0o600); err != nil {
				t.Fatal(err)
			}
			h := newHolder()
			h.value.Store(&View{Snap: fixture(t)})
			srv := server{views: h, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
			srv.cfg.DataRoot = root
			w := httptest.NewRecorder()
			srv.handler().ServeHTTP(w, httptest.NewRequest("GET", "/api/session?id=session:test", nil))
			body := w.Body.String()
			if w.Code != 200 {
				t.Fatalf("%d %s", w.Code, body)
			}
			if strings.Contains(body, "leak") {
				t.Fatalf("read a marker file outside the data root: %s", body)
			}
			if has := strings.Contains(body, `"markers":{"gate":1}`); has == escape {
				t.Fatalf("markers served = %v, escape = %v", has, escape)
			}
		})
	}
}
