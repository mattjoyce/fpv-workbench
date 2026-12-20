package serve

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/extract"
	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	picturestats "github.com/mattjoyce/fpv-workbench/internal/picture"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
	"golang.org/x/sys/unix"
)

func pictureLaneStore(t *testing.T) (*jobs.Store, *jobs.Queue, string) {
	t.Helper()
	cache := t.TempDir()
	store, err := jobs.Open(cache)
	if err != nil {
		t.Fatal(err)
	}
	q, err := jobs.NewQueue(store, jobs.Policy{Timeout: time.Second, Restarts: 1, Window: time.Minute})
	if err != nil {
		_ = store.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { q.Close(); _ = store.Close() })
	return store, q, cache
}

func TestRecordingLanesReadOnlyAndPartialCaches(t *testing.T) {
	t.Parallel()
	for _, kinds := range [][]string{{traces.KindPicture, traces.KindVideo}, {traces.KindPicture}, {traces.KindVideo}, {}} {
		t.Run("cache "+filepath.Join(kinds...), func(t *testing.T) {
			t.Parallel()
			store, q, cache := pictureLaneStore(t)
			snap := fixture(t)
			rec, _ := snap.find(typeRecording, "rec:cccccccccccc")
			tools := Tools{FFmpeg: Tool{Version: "test-ffmpeg, sha256:abcdef"}}
			for _, kind := range kinds {
				columns := []traces.Column{{Name: "time_us", Type: traces.I64, Data: []int64{0, 500000, 1000000}}}
				names := []string{"luma_mean", "luma_sd", "sat", "hf", "diff_prev", "rowjit", "hf_exc", "chroma_hf", "band_rowjit", "band_chroma_hf", "chroma_burst", "row_shift"}
				if kind == traces.KindVideo {
					names = []string{"quality"}
				}
				for _, name := range names {
					data := []int64{10, 30, traces.Missing}
					if kind == traces.KindPicture && name != "diff_prev" {
						data = []int64{10, 30, 20}
					}
					columns = append(columns, traces.Column{Name: name, Type: traces.I32, Decimals: 1, Data: data})
				}
				key := extract.TraceKey(kind, rec.SHA256, tools.FFmpeg.Version)
				m, err := q.Do(t.Context(), jobs.Job{Key: key, Run: func(_ context.Context, f *os.File) error {
					return traces.Write(f, traces.File{Kind: kind, Logs: []traces.Log{{Index: 1, Rows: 3, Info: map[string]string{"fps": "2/1", "width": "720", "height": "480"}, Columns: columns}}})
				}}, false)
				if err != nil || m.Result != "ok" {
					t.Fatalf("%+v %v", m, err)
				}
			}
			lock, err := os.OpenFile(filepath.Join(cache, "heavy.lock"), os.O_RDWR|os.O_CREATE, 0o600)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = lock.Close() }()
			if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = unix.Flock(int(lock.Fd()), unix.LOCK_UN) }()
			h := newHolder()
			h.value.Store(&View{Snap: snap, Tools: tools})
			counted := &countingQueue{jobQueue: q}
			srv := server{views: h, store: store, queue: counted, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
			path := "/api/v2/lanes?id=" + rec.ID
			w := httptest.NewRecorder()
			srv.handler().ServeHTTP(w, httptest.NewRequest("GET", path, nil))
			if len(kinds) == 0 {
				if w.Code != 404 {
					t.Fatal(w.Code)
				}
				return
			}
			if w.Code != 200 {
				t.Fatalf("%d %s", w.Code, w.Body.String())
			}
			var body lanesResponse
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			var keys []string
			for _, lane := range body.Lanes {
				keys = append(keys, lane.Key)
				if lane.Unit != "share" && (len(lane.V) != 2 || lane.V[0] == nil || *lane.V[0] != 2 || ((lane.Key == "motion" || lane.Key == "match") && lane.V[1] != nil)) {
					t.Fatal(lane)
				}
			}
			want := []string{}
			for _, kind := range kinds {
				if kind == traces.KindPicture {
					want = append(want, "brightness", "contrast", "saturation", "sharpness", "motion")
				} else {
					want = append(want, "match")
				}
			}
			if len(kinds) > 0 && kinds[0] == traces.KindPicture {
				want = append(want, "breakup", "colour_loss", "colour_noise", "tearing", "snow", "frozen", "black", "no_picture")
			}
			if !reflect.DeepEqual(keys, want) {
				t.Fatal(keys, want)
			}
			tag := w.Header().Get("ETag")
			r := httptest.NewRequest("GET", path, nil)
			r.Header.Set("If-None-Match", tag)
			again := httptest.NewRecorder()
			srv.handler().ServeHTTP(again, r)
			if again.Code != 304 || again.Body.Len() != 0 {
				t.Fatal(again.Code)
			}
			snap.facts[typeRecording][0].At = "2026-01-02T10:00:05+11:00"
			moved := httptest.NewRecorder()
			srv.handler().ServeHTTP(moved, httptest.NewRequest("GET", path, nil))
			if moved.Header().Get("ETag") != tag {
				t.Fatal("placement changed validator")
			}
			if counted.calls.Load() != 0 {
				t.Fatal("started a job")
			}
		})
	}
}

func TestRecordingLaneFailures(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		failed bool
		clock  []int64
		code   int
	}{
		{"failed job", true, nil, 404}, {"bad clock", false, []int64{1000000, 0}, 422},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store, q := testStore(t)
			snap := fixture(t)
			rec, _ := snap.find(typeRecording, "rec:cccccccccccc")
			tools := Tools{FFmpeg: Tool{Version: "test-ffmpeg"}}
			key := extract.TraceKey(traces.KindPicture, rec.SHA256, tools.FFmpeg.Version)
			_, err := q.Do(t.Context(), jobs.Job{Key: key, Run: func(_ context.Context, f *os.File) error {
				if tc.failed {
					return errors.New("unreadable picture")
				}
				return traces.Write(f, traces.File{Kind: traces.KindPicture, Logs: []traces.Log{{Index: 1, Rows: 2, Columns: []traces.Column{{Name: "time_us", Type: traces.I64, Data: tc.clock}}}}})
			}}, false)
			if err != nil {
				t.Fatal(err)
			}
			h := newHolder()
			h.value.Store(&View{Snap: snap, Tools: tools})
			srv := server{views: h, store: store, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
			w := httptest.NewRecorder()
			srv.handler().ServeHTTP(w, httptest.NewRequest("GET", "/api/v2/lanes?id="+rec.ID, nil))
			if w.Code != tc.code {
				t.Fatalf("%d %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestRecordingBreakupUsesSessionBaseline(t *testing.T) {
	t.Parallel()
	store, q, _ := pictureLaneStore(t)
	snap := fixture(t)
	rec, _ := snap.find(typeRecording, "rec:cccccccccccc")
	donor := rec
	donor.ID = "rec:dddddddddddd"
	donor.SessionID = "session:test"
	donor.SHA256 = strings.Repeat("d", 64)
	snap.facts[typeRecording] = append(snap.facts[typeRecording], donor)
	tools := Tools{FFmpeg: Tool{Version: "test-ffmpeg"}}
	for _, f := range []fact{rec, donor} {
		p := picturestats.NewLog(720, 480, 10, 1)
		for i := range 10 {
			diff, sat := 2.0, float32(20)
			if f.ID == rec.ID {
				sat = 1
				if i < 7 {
					diff = 0
				}
			}
			picturestats.Append(&p, int64(i)*100000, picturestats.Stats{LumaMean: 100, LumaSD: 30, Sat: sat, HFExc: 3, RowJit: 2, DiffPrev: &diff})
		}
		m, err := q.Do(t.Context(), jobs.Job{Key: extract.TraceKey(traces.KindPicture, f.SHA256, tools.FFmpeg.Version), Run: func(_ context.Context, out *os.File) error {
			return traces.Write(out, traces.File{Kind: traces.KindPicture, Logs: []traces.Log{p}})
		}}, false)
		if err != nil || m.Result != "ok" {
			t.Fatal(m, err)
		}
	}
	h := newHolder()
	h.value.Store(&View{Snap: snap, Tools: tools})
	srv := server{views: h, store: store, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	w := httptest.NewRecorder()
	srv.handler().ServeHTTP(w, httptest.NewRequest("GET", "/api/v2/lanes?id="+rec.ID, nil))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var body lanesResponse
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, lane := range body.Lanes {
		if lane.Key == "colour_loss" {
			found = true
			if len(lane.V) != 1 || lane.V[0] == nil || *lane.V[0] != 1 {
				t.Fatal(lane)
			}
		}
	}
	if !found {
		t.Fatal("no colour lane")
	}
}

func TestDonorFailuresStayInBasis(t *testing.T) {
	t.Parallel()
	for _, failure := range []string{"missing", "failed", "damaged", "unreadable", "bad picture"} {
		t.Run(failure, func(t *testing.T) {
			t.Parallel()
			store, q, cache := pictureLaneStore(t)
			snap := fixture(t)
			rec, _ := snap.find(typeRecording, "rec:cccccccccccc")
			donor := rec
			donor.ID = "rec:dddddddddddd"
			donor.SessionID = "session:test"
			donor.SHA256 = strings.Repeat("d", 64)
			snap.facts[typeRecording] = append(snap.facts[typeRecording], donor)
			tools := Tools{FFmpeg: Tool{Version: "test-ffmpeg"}}
			for _, f := range []fact{rec, donor} {
				if f.ID == donor.ID && failure == "missing" {
					continue
				}
				p := picturestats.NewLog(720, 480, 10, 1)
				for i := range 10 {
					diff := 0.0
					picturestats.Append(&p, int64(i)*100000, picturestats.Stats{LumaMean: 100, LumaSD: 30, Sat: 20, DiffPrev: &diff})
				}
				if f.ID == donor.ID && failure == "bad picture" {
					p.Info["fps"] = "invalid"
				}
				key := extract.TraceKey(traces.KindPicture, f.SHA256, tools.FFmpeg.Version)
				m, err := q.Do(t.Context(), jobs.Job{Key: key, Run: func(_ context.Context, out *os.File) error {
					if f.ID == donor.ID {
						if failure == "failed" {
							return errors.New("donor failed")
						}
						if failure == "unreadable" {
							_, err := out.WriteString("not traces")
							return err
						}
					}
					return traces.Write(out, traces.File{Kind: traces.KindPicture, Logs: []traces.Log{p}})
				}}, false)
				if err != nil {
					t.Fatal(err)
				}
				if f.ID == donor.ID && failure == "damaged" {
					path, err := key.Path()
					if err != nil {
						t.Fatal(err)
					}
					if err = os.WriteFile(filepath.Join(cache, path, "output"), []byte("damaged"), 0600); err != nil {
						t.Fatal(err)
					}
				} else if failure != "failed" && m.Result != "ok" {
					t.Fatal(m)
				}
			}
			h := newHolder()
			h.value.Store(&View{Snap: snap, Tools: tools})
			srv := server{views: h, store: store, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
			w := httptest.NewRecorder()
			srv.handler().ServeHTTP(w, httptest.NewRequest("GET", "/api/v2/lanes?id="+rec.ID, nil))
			if w.Code != 200 {
				t.Fatal(w.Code, w.Body.String())
			}
			var body lanesResponse
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if body.Basis == nil || body.Basis.Baseline != "clip-no-session-baseline" || len(body.Basis.Skipped) != 1 || body.Basis.Skipped[0].ID != donor.ID || body.Basis.Skipped[0].Reason == "" {
				t.Fatalf("%+v", body.Basis)
			}
		})
	}
}
