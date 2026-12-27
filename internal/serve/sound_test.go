package serve

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"os/exec"
	"testing"
)

// A sound recording starts before the clips of its session, so a page that
// took it for a clip waited on a remux that could never be made.
func TestSoundRecordingIsNoClip(t *testing.T) {
	t.Parallel()
	sound := fact{raw: json.RawMessage(`{}`), fields: fields{ID: "rec:eeeeeeeeeeee", At: "2026-01-02T10:00:00Z", Kind: kindSound}}
	clip := fact{raw: json.RawMessage(`{}`), fields: fields{ID: "rec:ffffffffffff", At: "2026-01-02T10:01:00Z", Kind: "dvr"}}
	got := timedObjects([]fact{sound, clip}, "recording")
	if _, ok := got[0]["url"]; ok || got[1]["url"] != "/video/ffffffffffff" || got[0]["audio_url"] != "/audio/eeeeeeeeeeee" || got[1]["audio_url"] != nil {
		t.Fatalf("%v", got)
	}

	store, _ := testStore(t)
	snap := fixture(t)
	snap.facts[typeRecording] = append(snap.facts[typeRecording], sound)
	h := newHolder()
	h.value.Store(&View{Snap: snap})
	srv := server{views: h, store: store, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	w := httptest.NewRecorder()
	srv.handler().ServeHTTP(w, httptest.NewRequest("GET", "/video/eeeeeeeeeeee", nil))
	if w.Code != 404 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
}

func TestZoomSoundAvailabilityState(t *testing.T) {
	t.Parallel()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node")
	}
	out, err := exec.CommandContext(t.Context(), node, "testdata/zoomsound.test.js").CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
