package serve

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/blackbox"
	"github.com/mattjoyce/fpv-workbench/internal/extract"
	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

// erpmCSV is a decoded log with eRPM columns: bin 0 holds two readings, bin 1
// one reading and one 0 (no telemetry), bin 2 only a 0.
const erpmCSV = `time (us),rcCommand[0],rcCommand[1],rcCommand[2],rcCommand[3],vbatLatest (V),amperageLatest (A),accSmooth[0],accSmooth[1],accSmooth[2],gyroADC[0],gyroADC[1],gyroADC[2],motor[0],motor[1],motor[2],motor[3],eRPM[0],eRPM[1],eRPM[2],eRPM[3]
1000000,1,2,-3,1000,4.2,2,0,0,2048,1,2,3,100,101,102,103,3000,3100,3200,3300
1010000,1,2,-3,1000,4.2,2,0,0,2048,1,2,3,100,101,102,103,3200,3100,3200,3300
1040000,1,2,-3,1000,4.2,2,0,0,2048,1,2,3,100,101,102,103,0,3100,3200,3300
1050000,1,2,-3,1000,4.2,2,0,0,2048,1,2,3,100,101,102,103,3400,3100,3200,3300
1080000,1,2,-3,1000,4.2,2,0,0,2048,1,2,3,100,101,102,103,0,0,0,0
`

func erpmLog(t *testing.T, headers string) traces.Log {
	t.Helper()
	d := blackbox.Decoded{Index: 1, CSV: strings.NewReader(erpmCSV)}
	if headers != "" {
		d.Headers = strings.NewReader(headers)
	}
	l, err := blackbox.Parse(d)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestBlackboxServesERPMAndPoles(t *testing.T) {
	t.Parallel()
	out, err := thinBlackbox("bb:erpm", "2026-01-02T10:00:00+11:00", erpmLog(t, "motor_poles, 14\n"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		T     []float64  `json:"t"`
		M0    []float64  `json:"m0"`
		E0    []*float64 `json:"e0"`
		E1    []*float64 `json:"e1"`
		E2    []*float64 `json:"e2"`
		E3    []*float64 `json:"e3"`
		Unit  string     `json:"e_unit"`
		Poles int        `json:"poles"`
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.Poles != 14 || got.Unit != "100 erpm" || len(got.T) != 3 {
		t.Fatalf("poles %d unit %q bins %d: %s", got.Poles, got.Unit, len(got.T), b)
	}
	if len(got.M0) != 3 || got.M0[0] != 100 {
		t.Errorf("m0 %v", got.M0)
	}
	// Bin 0 is a mean, bin 1 leaves out the 0 reading, bin 2 has no reading.
	want0 := []any{3100.0, 3400.0, nil}
	for i, w := range want0 {
		v := got.E0[i]
		if (w == nil) != (v == nil) || (v != nil && *v != w.(float64)) {
			t.Errorf("e0[%d] = %v, want %v", i, v, w)
		}
	}
	if got.E1[2] != nil || got.E3[0] == nil || *got.E3[0] != 3300 || len(got.E2) != 3 {
		t.Errorf("e1/e2/e3 %s", b)
	}
}

func TestBlackboxWithoutERPMOrPolesOmitsThem(t *testing.T) {
	t.Parallel()
	// The fixture log has no eRPM columns and no headers: nothing of either is served.
	out, err := thinBlackbox("bb:first", "2026-01-02T10:00:00+11:00", fixtureLog(t, false))
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"e0", "e1", "e2", "e3", "e_unit", "poles"} {
		if _, ok := out[k]; ok {
			t.Errorf("%s served for a log that has none", k)
		}
	}
	for _, poles := range []string{"", "abc", "7", "0", "-14"} {
		l := erpmLog(t, "motor_poles, "+poles+"\n")
		out, err := thinBlackbox("bb:erpm", "2026-01-02T10:00:00+11:00", l)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := out["poles"]; ok {
			t.Errorf("poles %q served", poles)
		}
		if _, ok := out["e0"]; !ok {
			t.Errorf("poles %q hid the eRPM", poles)
		}
	}
}

func TestAPIBBCarriesERPMThroughTheCache(t *testing.T) {
	t.Parallel()
	store, q := testStore(t)
	snap := fixture(t)
	tools := Tools{Decoder: Tool{Version: "invented-decoder"}}
	f, _ := snap.find(typeBlackbox, "bb:first")
	log := erpmLog(t, "motor_poles, 14\n")
	m, err := q.Do(context.Background(), jobs.Job{Key: extract.KeyFor(extract.DecodeJob, f.File.SHA256, tools.Decoder.Version), Run: func(_ context.Context, out *os.File) error {
		return traces.Write(out, traces.File{Kind: traces.KindBlackbox, Logs: []traces.Log{log}})
	}}, false)
	if err != nil || m.Result != "ok" {
		t.Fatalf("publish %v %v", m, err)
	}
	h := newHolder()
	h.value.Store(&View{Snap: snap, Tools: tools})
	srv := server{views: h, store: store, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	w := httptest.NewRecorder()
	srv.handler().ServeHTTP(w, httptest.NewRequest("GET", "/api/bb?id=bb:first", nil))
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	var got struct {
		T     []float64  `json:"t"`
		E2    []*float64 `json:"e2"`
		Poles int        `json:"poles"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Poles != 14 || len(got.E2) != len(got.T) || got.E2[0] == nil || *got.E2[0] != 3200 || got.E2[2] != nil {
		t.Fatalf("poles %d e2 %v t %v", got.Poles, got.E2, got.T)
	}
}
