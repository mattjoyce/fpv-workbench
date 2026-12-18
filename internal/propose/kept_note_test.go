package propose

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/anam"
)

// An event the workbench classed under detector method 1 that nobody touched is
// not kept against method 2, while a person's note and the 12-12 script's note
// still are.
func TestKeptIgnoresTheWorkbenchsOwnEarlierNote(t *testing.T) {
	t.Parallel()
	oldNote := strings.Replace(inferredNote(), "accelerometer-jolts/2", "accelerometer-jolts/1", 1)
	if oldNote == inferredNote() || !inferredByWorkbench(inferredNote()) || !inferredByWorkbench(oldNote) {
		t.Fatalf("the default note no longer has the shape the kept check knows: %q", inferredNote())
	}
	def, err := json.Marshal(inferredNote())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		note string
		kept bool
	}{
		{oldNote, false},
		{"Checked on video by Matt: it hit the pole.", true},
		{"Classed from the accelerometer by scripts/flight_events.py; not yet checked on video.", true},
	} {
		held, err := json.Marshal(c.note)
		if err != nil {
			t.Fatal(err)
		}
		payload, err := json.Marshal(map[string]json.RawMessage{"note": held})
		if err != nil {
			t.Fatal(err)
		}
		f := &recFact{Type: "activity.flight-event", ID: "event:x", Live: &anam.Entry{Payload: payload}, Fields: fields{"note": held}}
		got := (&recBuild{}).kept(f, fields{"note": def})
		if (got != nil) != c.kept {
			t.Errorf("%q: kept %+v, want kept=%v", c.note, got, c.kept)
		}
	}
}
