package anam

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/config"
)

// liveClient returns a client for the Anam the machine config names. It skips when
// there is no config, no token file, or no daemon answering /healthz.
func liveClient(t *testing.T) *Client {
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
	if info, err := os.Stat(cfg.TokenFile); err != nil || !info.Mode().IsRegular() {
		t.Skip("no token file on this machine")
	}
	c, err := New(cfg.AnamURL, cfg.TokenFile, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	if err := c.Health(t.Context()); err != nil {
		t.Skip("anam is not reachable: ", err)
	}
	return c
}

// TestLiveAnam runs against the real daemon. It prints no payload: only the
// status, the definition list and the rules of one definition.
func TestLiveAnam(t *testing.T) { liveChecks(t, liveClient(t)) }

// liveChecks is the body of the live test. A test against the invented Anam runs
// it too, so it is exercised on machines with no token.
func liveChecks(t *testing.T, c *Client) {
	t.Helper()
	st, err := c.Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("daemon %s, record at W %d", st.Version, st.W)
	list, err := c.Definitions(t.Context())
	if err != nil || len(list) == 0 {
		t.Fatal(len(list), err)
	}
	t.Logf("%d types", len(list))
	// Question left open by the research: does activity.flight-event enforce an id
	// pattern? Print the id rules so the answer can be recorded in card 2.15.
	d, err := c.Definition(t.Context(), typeEvent)
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(d.Schema, &schema); err != nil {
		t.Fatal(err)
	}
	t.Logf("%s v%d schema.properties.id = %s", typeEvent, d.Version, schema.Properties["id"])

	// A session that is not on the record is an empty snapshot at a W.
	snap, err := NewReader(c).ReadSnapshot(t.Context(), "session:2000-01-01-not-a-real-session")
	if w, ok := snap.Watermark(); err != nil || !ok || len(snap.Facts()) != 0 {
		t.Fatal(w, ok, err)
	}
	if session := os.Getenv("FPV_WORKBENCH_LIVE_SESSION"); session != "" {
		snap, err := NewReader(c).ReadSnapshot(t.Context(), session)
		if err != nil {
			t.Fatal(err)
		}
		w, _ := snap.Watermark()
		t.Logf("%s at W %d holds %d live facts", session, w, len(snap.Facts()))
	}
}
