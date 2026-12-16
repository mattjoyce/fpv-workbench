package serve

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/anam"
	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/jobs"
)

// TestLiveParity never extracts or calls Python's video endpoint. The coordinator
// prepares telemetry and cached Python MP4s before enabling it. Media is serial.
func TestLiveParity(t *testing.T) {
	oracle := strings.TrimRight(os.Getenv("FPV_WORKBENCH_PARITY_ORACLE"), "/")
	if oracle == "" {
		t.Skip("set FPV_WORKBENCH_PARITY_ORACLE to run live parity")
	}
	path := os.Getenv("FPV_WORKBENCH_CONFIG")
	if path == "" {
		t.Skip("set FPV_WORKBENCH_CONFIG for live parity")
	}
	cfg, err := config.Load(path, nil)
	if err != nil {
		t.Skipf("machine config unavailable: %v", err)
	}
	if _, err := config.Within("parity data root", 3*time.Second, func() (os.FileInfo, error) { return os.Stat(filepath.Join(cfg.DataRoot, "flights")) }); err != nil {
		t.Skipf("data root unavailable: %v", err)
	}
	client, err := anam.New(cfg.AnamURL, cfg.TokenFile, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if _, err := client.Status(context.Background()); err != nil {
		t.Skipf("Anam unavailable: %v", err)
	}
	store, err := jobs.Open(cfg.CacheDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	}()
	queue, err := jobs.NewQueue(store, jobs.Policy{Timeout: cfg.JobTimeout, Restarts: cfg.WorkerRestarts, Window: cfg.WorkerRestartWindow})
	if err != nil {
		t.Fatal(err)
	}
	defer queue.Close()
	h := newHolder()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	refresh := refresher{views: h, client: client, reader: anam.NewReader(client), cfg: cfg, log: log}
	srv := server{views: h, store: store, queue: queue, cfg: cfg, log: log}
	ours := localServer(t, srv.handler())
	defer ours.Close()
	hc := &http.Client{Timeout: cfg.JobTimeout + 30*time.Second, Transport: &http.Transport{Proxy: nil}}
	defer hc.CloseIdleConnections()
	fetch := func(origin, path string) (int, []byte, http.Header) {
		t.Helper()
		response, err := hc.Get(origin + path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = response.Body.Close() }()
		body, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		return response.StatusCode, body, response.Header
	}
	decode := func(body []byte) map[string]any {
		t.Helper()
		var v map[string]any
		if err := json.Unmarshal(body, &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	sameW := func(path string) (map[string]any, map[string]any) {
		t.Helper()
		for attempt := range 4 {
			refresh.refresh(context.Background())
			a, ab, _ := fetch(ours.URL, path)
			b, bb, _ := fetch(oracle, path)
			if a != 200 || b != 200 {
				t.Fatalf("%s status Go %d Python %d", path, a, b)
			}
			av, bv := decode(ab), decode(bb)
			if av["w"] == bv["w"] {
				return av, bv
			}
			if attempt < 3 {
				time.Sleep(20 * time.Second)
			}
		}
		t.Fatalf("%s watermarks did not converge", path)
		return nil, nil
	}
	a, b := sameW("/api/sessions")
	if !reflect.DeepEqual(a, b) {
		t.Fatal("session list differs")
	}
	for _, path := range []string{"/", "/static/app.js", "/static/app.css"} {
		ac, ab, ah := fetch(ours.URL, path)
		bc, bb, bh := fetch(oracle, path)
		// app.js adds the W and Anam status line the card asks for, so only
		// its status and type are compared. Byte parity of the unchanged
		// page was shown at fe7aa65.
		sameBytes := path == "/static/app.js" || bytes.Equal(ab, bb)
		if ac != bc || !sameBytes || ah.Get("Content-Type") != bh.Get("Content-Type") {
			t.Errorf("page differs at %s", path)
		}
	}
	for _, path := range []string{"/unknown", "/api/session", "/api/session?id=unknown", "/api/bb", "/api/bb?id=unknown", "/api/tx", "/api/tx?id=unknown", "/video/bad", "/video/000000000000"} {
		a, _, _ := fetch(ours.URL, path)
		b, _, _ := fetch(oracle, path)
		if a != b {
			t.Errorf("%s Go %d Python %d", path, a, b)
		}
	}
	knownRadioMisses := map[string]bool{
		"txlog:fe1d9f8e359b": true, "txlog:98f50d4be137": true,
		"txlog:3c7487a94070": true, "txlog:653d5a7e53f3": true,
		"txlog:2fccbfa051a6": true, "txlog:382d49f6fd7c": true,
		"txlog:5f2c0b0d41f8": true,
	}
	bbCount, txCount, radioDifferences := 0, 0, 0
	for i, date := range []string{"2026-12-12", "2026-12-11", "2026-12-06"} {
		id := ""
		for _, row := range a["sessions"].([]any) {
			s := row.(map[string]any)
			if strings.Contains(s["id"].(string), date) {
				if id != "" {
					t.Fatalf("several sessions for %s", date)
				}
				id = s["id"].(string)
			}
		}
		if id == "" {
			t.Fatalf("missing session %s", date)
		}
		av, bv := sameW("/api/session?id=" + url.QueryEscape(id))
		if !reflect.DeepEqual(av, bv) {
			t.Fatalf("bundle %s differs", date)
		}
		for _, group := range []string{"blackbox", "radio"} {
			rows := av[group].([]any)
			want := []int{20, 9, 5}[i]
			if group == "radio" {
				want = []int{22, 11, 7}[i]
			}
			if len(rows) != want {
				t.Fatalf("%s %s logs %d, want %d", date, group, len(rows), want)
			}
			for _, row := range rows {
				id := row.(map[string]any)["id"].(string)
				route := "/api/bb?id="
				if group == "radio" {
					route = "/api/tx?id="
				}
				// Telemetry has no W of its own. Confirm both bundles immediately before it.
				_, _ = sameW("/api/session?id=" + url.QueryEscape(av["session"].(map[string]any)["id"].(string)))
				ac, ab, _ := fetch(ours.URL, route+url.QueryEscape(id))
				bc, bb, _ := fetch(oracle, route+url.QueryEscape(id))
				// Only a 12-06 radio log may be missing from Go's cache, and only with
				// the radio log's own answer. Any other 404 is a failure.
				if group == "radio" && date == "2026-12-06" && knownRadioMisses[id] && ac == 404 && bc == 200 {
					if string(ab) != `{"error":"no radio log"}` {
						t.Fatalf("%s 404 body %s", id, ab)
					}
					radioDifferences++
					continue
				}
				if ac != 200 || bc != 200 {
					t.Fatalf("%s Go %d Python %d, run extract first", id, ac, bc)
				}
				if group == "radio" {
					txCount++
					if !reflect.DeepEqual(decode(ab), decode(bb)) {
						t.Fatalf("radio %s differs", id)
					}
				} else {
					bbCount++
					changed, err := compareTelemetry(decode(ab), decode(bb))
					if err != nil {
						t.Fatalf("blackbox %s: %v", id, err)
					}
					t.Logf("%s cells differing by at most one ULP %d", id, changed)
				}
			}
		}
		if date == "2026-12-12" {
			t.Run("cached video", func(t *testing.T) { liveVideos(t, cfg, &srv, av) })
		}
	}
	// These seven 12-06 radio logs have sources outside evidence, as does the
	// 12-05 log txlog:b8801d8cf373, outside the sessions checked here.
	// Fewer than seven misses is fine once they are extracted.
	if radioDifferences > 7 {
		t.Fatalf("%d 12-06 radio misses, at most 7 are documented", radioDifferences)
	}
	t.Logf("blackbox %d, radio exact %d, documented 12-06 radio misses %d", bbCount, txCount, radioDifferences)
}

func compareTelemetry(a, b map[string]any) (int, error) {
	if len(a) != len(b) {
		return 0, fmt.Errorf("different keys")
	}
	changed := 0
	for key, av := range a {
		bv, ok := b[key]
		if !ok {
			return 0, fmt.Errorf("missing %s", key)
		}
		aa, series := av.([]any)
		if !series {
			if !reflect.DeepEqual(av, bv) {
				return 0, fmt.Errorf("%s differs", key)
			}
			continue
		}
		ba, ok := bv.([]any)
		if !ok || len(aa) != len(ba) {
			return 0, fmt.Errorf("%s lengths differ", key)
		}
		for i, x := range aa {
			if reflect.DeepEqual(x, ba[i]) {
				continue
			}
			xf, xok := x.(float64)
			yf, yok := ba[i].(float64)
			ulp := math.Max(math.Abs(math.Nextafter(xf, math.Inf(1))-xf), math.Abs(math.Nextafter(xf, math.Inf(-1))-xf))
			if !xok || !yok || math.IsNaN(xf) || math.IsNaN(yf) || math.Abs(xf-yf) > ulp {
				return changed, fmt.Errorf("%s[%d] differs by more than one ULP", key, i)
			}
			changed++
		}
	}
	return changed, nil
}
func liveVideos(t *testing.T, cfg config.Config, s *server, bundle map[string]any) {
	t.Helper()
	cache := os.Getenv("FPV_WORKBENCH_PARITY_ORACLE_CACHE")
	if cache == "" {
		t.Skip("set FPV_WORKBENCH_PARITY_ORACLE_CACHE to the prepared Python cache for video parity")
	}
	for _, row := range bundle["recordings"].([]any) {
		id := row.(map[string]any)["id"].(string)
		hex := strings.TrimPrefix(id, "rec:")
		python := filepath.Join(cache, "rec_"+hex+".mp4")
		if _, err := os.Stat(python); err != nil {
			t.Fatalf("Python video must be cached before parity: %s", id)
		}
		// HEAD warms only Go. No Python route can launch an unprepared remux.
		w := httptest.NewRecorder()
		s.handler().ServeHTTP(w, httptest.NewRequest(http.MethodHead, "/video/"+hex, nil))
		if w.Code != 200 {
			t.Fatalf("Go remux %s status %d", id, w.Code)
		}
		v := s.views.value.Load()
		rec, _ := v.Snap.find(typeRecording, id)
		key, err := remuxKey(rec, v.Tools)
		if err != nil {
			t.Fatal(err)
		}
		entry, err := key.Path()
		if err != nil {
			t.Fatal(err)
		}
		goFile := filepath.Join(cfg.CacheDir, entry, "output")
		ours, want := probeParity(t, cfg.FFprobe, goFile), probeParity(t, cfg.FFprobe, python)
		os, ws := ours["streams"], want["streams"]
		if !reflect.DeepEqual(os, ws) {
			t.Fatalf("%s streams or frame counts differ", id)
		}
		duration := func(v map[string]any) float64 {
			n, err := strconv.ParseFloat(v["format"].(map[string]any)["duration"].(string), 64)
			if err != nil {
				t.Fatal(err)
			}
			return n
		}
		if duration(ours) != duration(want) {
			t.Fatalf("%s duration differs", id)
		}
	}
}

func probeParity(t *testing.T, tool, path string) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmd := exec.Command(tool, "-v", "error", "-count_frames", "-show_entries", "format=duration:stream=index,codec_type,codec_name,width,height,nb_read_frames", "-of", "json", path)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := jobs.RunTool(ctx, cmd); err != nil {
		t.Fatalf("ffprobe: %v %s", err, out.String())
	}
	var value map[string]any
	if err := json.Unmarshal(out.Bytes(), &value); err != nil {
		t.Fatal(err)
	}
	return value
}
