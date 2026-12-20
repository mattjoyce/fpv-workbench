package events

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/anam"
	"github.com/mattjoyce/fpv-workbench/internal/blackbox"
	"github.com/mattjoyce/fpv-workbench/internal/config"
)

const liveSession = "2026-12-12-peace-park"

// machine loads the machine config and checks that the data root and the session
// answer. It skips on a machine without them, as the 3.x parity tests do, so CI
// stays green without the NAS.
func machine(t *testing.T) config.Config {
	t.Helper()
	path := os.Getenv("FPV_WORKBENCH_CONFIG")
	if path == "" {
		path = "../../config.yaml"
	}
	cfg, err := config.Load(path, nil)
	if errors.Is(err, fs.ErrNotExist) {
		t.Skip("no machine config")
	}
	if err != nil {
		t.Fatal(err)
	}
	ready := make(chan error, 1)
	go func() { _, err := os.Stat(filepath.Join(cfg.DataRoot, "flights", liveSession)); ready <- err }()
	select {
	case err := <-ready:
		if err != nil {
			t.Skipf("session unavailable: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Skip("data root not answering")
	}
	if _, _, err := blackbox.Version(t.Context(), cfg.BlackboxDecode); err != nil {
		t.Skipf("no decoder: %v", err)
	}
	return cfg
}

// copyRecord answers with the copy of the definition in testdata, so that the
// parity run needs no Anam.
type copyRecord struct{ t *testing.T }

func (c copyRecord) Definition(_ context.Context, typ string) (anam.Definition, error) {
	version, schema, raw := definitionCopy(c.t)
	return anam.Definition{Type: typ, Version: version, Schema: schema, Raw: raw}, nil
}

type oracle struct {
	W      uint64 `json:"w"`
	Events []struct {
		ID          string         `json:"id"`
		At          string         `json:"at"`
		Kind        string         `json:"kind"`
		Severity    string         `json:"severity"`
		Title       string         `json:"title"`
		LogID       string         `json:"log_id"`
		OffsetS     *float64       `json:"offset_s"`
		RecordingID string         `json:"recording_id"`
		VideoTimeS  *float64       `json:"video_time_s"`
		Values      map[string]any `json:"values"`
	} `json:"events"`
}

// TestThe1212EventsAreTheOnesOnAnam runs the whole command on 12-12, reading the
// machine's cache and writing nothing, and holds each event that has a kind to
// its counterpart among the 39 that are on Anam (testdata/events-2026-12-12.json,
// read from the record at W 453): the same kind, severity, title, log, clip and
// numbers, and a time within 50 ms. It skips on a machine without the data, or
// where the session is not extracted, since extracting the clips is an ffmpeg job
// of minutes that a test does not start.
func TestThe1212EventsAreTheOnesOnAnam(t *testing.T) {
	t.Parallel()
	cfg := machine(t)
	raw, err := os.ReadFile("testdata/events-2026-12-12.json")
	if err != nil {
		t.Fatal(err)
	}
	var want oracle
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	r := Run(t.Context(), cfg, liveSession, Options{Version: "test", Record: copyRecord{t}})
	if r.ExitCode() == exitUsage && strings.Contains(r.Error, "extract") {
		t.Skipf("not extracted on this machine: %s", r.Error)
	}
	if r.ExitCode() != 0 || !r.OK {
		t.Fatalf("exit %d: %s %+v", r.ExitCode(), r.Error, r.Skipped)
	}

	// The card's counts: 8 crashes, 19 knocks (18, and a bump on takeoff), 2 pulls,
	// 6 turtles, 2 blocked, and the 2 landings Anam holds as well.
	got := r.Summary.Classes
	for class, n := range map[Class]int{Armed: 20, Disarmed: 20, Crash: 8, Knock: 18, Takeoff: 1, Pull: 2, Turtle: 6, Blocked: 2, Landing: 2, ModeChange: 0, TurtleFlip: 6} {
		if got[class] != n {
			t.Errorf("%s: %d events, want %d", class, got[class], n)
		}
	}
	if knocks := got[Knock] + got[Takeoff]; knocks != 19 {
		t.Errorf("%d knocks, want 19", knocks)
	}

	var mine []Event
	for _, e := range r.Events {
		// The arms and disarms are new since the 39 went to Anam, so they are left out
		// of the comparison with them.
		if e.Proposable && e.Class != Armed && e.Class != Disarmed {
			mine = append(mine, e)
		}
	}
	if len(mine) != len(want.Events) {
		t.Fatalf("%d events with a kind, %d on Anam", len(mine), len(want.Events))
	}
	maxClip := 0.0
	for i, w := range want.Events {
		e := mine[i]
		id := w.ID
		at, err := time.Parse(time.RFC3339Nano, w.At)
		if err != nil {
			t.Fatal(err)
		}
		ours, err := time.Parse(time.RFC3339Nano, e.At)
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		if d := ours.Sub(at).Abs(); d > 50*time.Millisecond {
			t.Errorf("%s: at %s, Anam has %s", id, e.At, w.At)
		}
		if e.Kind != w.Kind || e.Severity != w.Severity || e.Title != w.Title {
			t.Errorf("%s: %q %q %q, Anam has %q %q %q", id, e.Kind, e.Severity, e.Title, w.Kind, w.Severity, w.Title)
		}
		if e.Clip == nil || "rec:"+e.Clip.SHA256[:12] != w.RecordingID {
			t.Errorf("%s: clip %+v, Anam has %s", id, e.Clip, w.RecordingID)
		} else if w.VideoTimeS != nil {
			maxClip = math.Max(maxClip, math.Abs(e.Clip.TimeS-*w.VideoTimeS))
		}
		if w.LogID != "" && (e.Source.Type != "blackbox" || !strings.HasPrefix(w.LogID, "bblog:"+e.Source.SHA256[:12]+"/") || !strings.HasSuffix(w.LogID, "/"+itoa(e.Source.Log))) {
			t.Errorf("%s: log %+v, Anam has %s", id, e.Source, w.LogID)
		}
		if w.OffsetS != nil && math.Abs(e.OffsetS-*w.OffsetS) > 0.06 {
			t.Errorf("%s: offset %v, Anam has %v", id, e.OffsetS, *w.OffsetS)
		}
		switch e.Class {
		case Crash, Landing, Knock, Takeoff:
			have := map[string]any{"jolts": float64(e.Values.Jolts), "peak_g": e.Values.PeakG, "width_ms": float64(*e.Values.WidthMs)}
			if !reflect.DeepEqual(have, w.Values) {
				t.Errorf("%s: values %v, Anam has %v", id, have, w.Values)
			}
		case Pull:
			have := map[string]any{"g": e.Values.PeakG, "width_ms": float64(*e.Values.WidthMs)}
			if !reflect.DeepEqual(have, w.Values) {
				t.Errorf("%s: values %v, Anam has %v", id, have, w.Values)
			}
		}
	}
	// Anam's video_time_s was read from the by-eye starts, and the clips are now
	// placed by the camera's turning (rung 3.2, which moves them by 50 to 100 ms
	// and puts the clip's clock at 1.001), so the times agree to a fraction of a
	// second and not to the frame. Four tenths of a second is the bar.
	if maxClip > 0.4 {
		t.Errorf("the clip times differ from Anam's by up to %.3f s", maxClip)
	}
	t.Logf("12-12: %d events in %d arms, %d with a clip, clip times within %.3f s of Anam's, %d suggestions", len(r.Events), len(r.Arms), r.Summary.WithClip, maxClip, len(r.Suggestions))
}

func itoa(n int) string { return strconv.Itoa(n) }

// TestTheCopyOfTheDefinitionIsTheLiveOne reads the live definition of the event
// type and says whether testdata/activity.flight-event.json still names the same
// kinds and severities, and whether the table holds against the live one. It
// skips without the daemon.
func TestTheCopyOfTheDefinitionIsTheLiveOne(t *testing.T) {
	t.Parallel()
	path := os.Getenv("FPV_WORKBENCH_CONFIG")
	if path == "" {
		path = "../../config.yaml"
	}
	cfg, err := config.Load(path, nil)
	if errors.Is(err, fs.ErrNotExist) {
		t.Skip("no machine config")
	}
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(cfg.TokenFile); err != nil || !info.Mode().IsRegular() {
		t.Skip("no token file on this machine")
	}
	c, err := anam.New(cfg.AnamURL, cfg.TokenFile, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.Health(t.Context()); err != nil {
		t.Skip("anam is not reachable: ", err)
	}
	live, err := c.Definition(t.Context(), Type)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Check(live.Version, live.Schema); err != nil {
		t.Fatalf("the table does not hold against the live definition: %v", err)
	}
	enums := func(schema []byte) map[string][]string {
		var s struct {
			Properties map[string]struct {
				Enum []string `json:"enum"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(schema, &s); err != nil {
			t.Fatal(err)
		}
		return map[string][]string{"kind": s.Properties["kind"].Enum, "severity": s.Properties["severity"].Enum}
	}
	version, schema, _ := definitionCopy(t)
	if live.Version != version || !reflect.DeepEqual(enums(live.Schema), enums(schema)) {
		t.Errorf("the live definition is version %d with kinds %v and severities %v; the copy in testdata is version %d with %v and %v: refresh it and read what changed",
			live.Version, enums(live.Schema)["kind"], enums(live.Schema)["severity"], version, enums(schema)["kind"], enums(schema)["severity"])
	}
}
