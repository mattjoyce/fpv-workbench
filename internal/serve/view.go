package serve

import (
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/anam"
)

const (
	typeSession   = "activity.session"
	typeSite      = "place.site"
	typeFlight    = "activity.flight"
	typeEvent     = "activity.flight-event"
	typeRecording = "media.recording"
	typeBlackbox  = "activity.flight.betaflight"
	typeRadio     = "activity.flight.edgetx"
	typeFinding   = "record.finding"
	typeWeather   = "place.weather.open-meteo"
)

var facetTypes = []string{typeSession, typeSite, typeFlight, typeEvent, typeRecording, typeBlackbox, typeRadio, typeFinding, typeWeather}

// Snapshot keeps raw payloads and join fields from one complete Anam read.
// Its contents are private and are never edited after construction.
type Snapshot struct {
	W      uint64
	ReadAt time.Time
	facts  map[string][]fact
}
type fact struct {
	contextPresent bool
	raw            json.RawMessage
	fields
}
type fields struct {
	ID        string  `json:"id"`
	At        string  `json:"at"`
	EndedAt   string  `json:"ended_at"`
	Time      string  `json:"time"`
	SessionID string  `json:"session_id"`
	FlightID  string  `json:"flight_id"`
	SiteID    string  `json:"site_id"`
	Context   *string `json:"context"`
	Path      string  `json:"path"`
	SHA256    string  `json:"sha256"`
	File      struct {
		Path   string `json:"path"`
		SHA256 string `json:"sha256"`
	} `json:"file"`
	LogIndex int `json:"log_index"`
	Arms     []struct {
		LogID string `json:"log_id"`
	} `json:"arms"`
	Recordings []struct {
		RecordingID string `json:"recording_id"`
	} `json:"recordings"`
	About []string `json:"about"`
}

func buildSnapshot(all anam.Facets, now time.Time) (*Snapshot, error) {
	s := &Snapshot{W: all.W, ReadAt: now, facts: make(map[string][]fact)}
	for _, e := range all.Entries {
		if !slices.Contains(facetTypes, e.Type) {
			return nil, fmt.Errorf("unexpected facet type")
		}
		if !e.Live() {
			continue
		}
		var f fields
		if err := json.Unmarshal(e.Payload, &f); err != nil || f.ID == "" {
			return nil, fmt.Errorf("%s payload has no usable fields", e.Type)
		}
		for _, stamp := range []string{f.At, f.EndedAt, f.Time} {
			if stamp != "" {
				if _, err := time.Parse(time.RFC3339Nano, stamp); err != nil {
					return nil, fmt.Errorf("%s payload has an unusable time", e.Type)
				}
			}
		}
		if e.Type != typeSite && e.Type != typeFinding && e.Type != typeWeather && f.At == "" {
			return nil, fmt.Errorf("%s payload has no at", e.Type)
		}
		if e.Type == typeWeather && f.Time == "" {
			return nil, fmt.Errorf("weather payload has no time")
		}
		var keys map[string]json.RawMessage
		if err := json.Unmarshal(e.Payload, &keys); err != nil {
			return nil, err
		}
		_, contextPresent := keys["context"]
		s.facts[e.Type] = append(s.facts[e.Type], fact{raw: slices.Clone(e.Payload), fields: f, contextPresent: contextPresent})
	}
	return s, nil
}
func (s *Snapshot) find(typ, id string) (fact, bool) {
	if s != nil {
		for _, f := range s.facts[typ] {
			if f.ID == id {
				return f, true
			}
		}
	}
	return fact{}, false
}
func (f fact) object() map[string]any {
	var m map[string]any
	// buildSnapshot already checked the object. A fresh decode owns every nested value.
	_ = json.Unmarshal(f.raw, &m)
	return m
}
func instant(s string) float64 {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return float64(t.UnixMicro()) / 1e6
}
func (f fact) end() string {
	if f.EndedAt != "" {
		return f.EndedAt
	}
	return f.At
}
