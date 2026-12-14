package events

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// definitionCopy reads testdata/activity.flight-event.json, the manifest as Anam
// served it at W 453 (definition version 1), and returns its version and schema.
func definitionCopy(t *testing.T) (int, []byte, []byte) {
	t.Helper()
	raw, err := os.ReadFile("testdata/activity.flight-event.json")
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Meta struct {
			Type    string `json:"facet_type"`
			Version int    `json:"definition_version"`
		} `json:"meta"`
		Schema json.RawMessage `json:"schema"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if m.Meta.Type != Type {
		t.Fatalf("the copy is of %q", m.Meta.Type)
	}
	return m.Meta.Version, m.Schema, raw
}

func TestTheTableHoldsAgainstTheDefinitionOfTheEventType(t *testing.T) {
	t.Parallel()
	version, schema, _ := definitionCopy(t)
	c, err := Check(version, schema)
	if err != nil {
		t.Fatal(err)
	}
	if c.Definition != version {
		t.Errorf("checked against version %d", c.Definition)
	}
	// What the 12-12 events went to Anam as: the card's own pairs.
	for class, want := range map[Class][2]string{
		Crash: {"crash", "major"}, Landing: {"landing", "info"}, Knock: {"crash", "minor"}, Takeoff: {"crash", "minor"},
		Pull: {"manoeuvre", "info"}, Turtle: {"turtle", "info"}, Blocked: {"rearm-attempt", "info"},
	} {
		kind, sev, ok := c.Kind(class)
		if !ok || kind != want[0] || sev != want[1] {
			t.Errorf("%s is %q %q %v, want %v", class, kind, sev, ok, want)
		}
	}
}

func TestAClassWithNoKindIsASuggestionAndNeverAFactsLine(t *testing.T) {
	t.Parallel()
	version, schema, _ := definitionCopy(t)
	c, err := Check(version, schema)
	if err != nil {
		t.Fatal(err)
	}
	for _, class := range []Class{ModeChange, TurtleFlip} {
		if kind, sev, ok := c.Kind(class); ok || kind != "" || sev != "" {
			t.Errorf("%s has %q %q", class, kind, sev)
		}
	}
	if _, _, ok := c.Kind("no-such-class"); ok {
		t.Error("a class the table does not hold has a kind")
	}
	for _, m := range c.Mappings() {
		if !m.Proposable && m.Why == "" {
			t.Errorf("%s has no kind and no suggestion", m.Class)
		}
	}
}

func TestEveryClassIsInTheTableOnce(t *testing.T) {
	t.Parallel()
	seen := map[Class]bool{}
	for _, c := range Classes() {
		if seen[c] {
			t.Errorf("%s twice", c)
		}
		seen[c] = true
	}
	for _, c := range []Class{Crash, Landing, Knock, Takeoff, Pull, Turtle, TurtleFlip, Blocked, ModeChange} {
		if !seen[c] {
			t.Errorf("%s is not in the table", c)
		}
	}
}

func TestATableThatDriftsFromTheDefinitionFailsNamingTheClass(t *testing.T) {
	t.Parallel()
	version, schema, _ := definitionCopy(t)
	var s map[string]any
	if err := json.Unmarshal(schema, &s); err != nil {
		t.Fatal(err)
	}
	props := s["properties"].(map[string]any)
	drop := func(field, value string) []byte {
		cp := map[string]any{}
		for k, v := range props {
			cp[k] = v
		}
		f := map[string]any{}
		for k, v := range cp[field].(map[string]any) {
			f[k] = v
		}
		var keep []any
		for _, v := range f["enum"].([]any) {
			if v != value {
				keep = append(keep, v)
			}
		}
		f["enum"] = keep
		cp[field] = f
		out, err := json.Marshal(map[string]any{"properties": cp})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	for name, c := range map[string]struct {
		schema []byte
		want   string
	}{
		"manoeuvre was removed from the kinds":     {drop("kind", "manoeuvre"), "pull: kind \"manoeuvre\""},
		"minor was removed from the severities":    {drop("severity", "minor"), "knock: severity \"minor\""},
		"rearm-attempt was removed from the kinds": {drop("kind", "rearm-attempt"), "blocked: kind"},
	} {
		_, err := Check(version, c.schema)
		if !errors.Is(err, ErrTable) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := Check(1, []byte(`{"properties":{}}`)); !errors.Is(err, ErrTable) {
		t.Errorf("a schema with no kinds: %v", err)
	}
	if _, err := Check(1, []byte(`not json`)); err == nil {
		t.Error("a schema that is not JSON was accepted")
	}
}

// The table is the one place a kind or a severity is named, so a change of
// Anam's vocabulary is a change of one file. Kinds that are also classes
// (crash, landing, turtle) are named by their constants.
func TestNoFileButTheTableNamesAKindOrASeverity(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	only := []string{"\"manoeuvre\"", "\"rearm-attempt\"", "\"major\"", "\"minor\""}
	for _, f := range files {
		if f == "table.go" || strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f) //nolint:gosec,nolintlint // The package's own source.
		if err != nil {
			t.Fatal(err)
		}
		for _, lit := range only {
			if strings.Contains(string(src), lit) {
				t.Errorf("%s names %s, which only table.go may", f, lit)
			}
		}
	}
}
