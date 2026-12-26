package serve

import (
	"cmp"
	"errors"
	"slices"
	"strings"
)

func sessionList(s *Snapshot) (map[string]any, error) {
	if s == nil {
		return nil, errors.New("Anam not answering") //nolint:staticcheck // Anam is the service's proper name.
	}
	facts := slices.Clone(s.facts[typeSession])
	slices.SortStableFunc(facts, func(a, b fact) int { return cmp.Compare(b.At, a.At) })
	out := make([]map[string]any, 0, len(facts))
	for _, f := range facts {
		m := f.object()
		row := map[string]any{}
		for _, key := range []string{"id", "title", "at", "ended_at", "site_id", "packs"} {
			row[key] = m[key]
		}
		out = append(out, row)
	}
	return map[string]any{"w": s.W, "sessions": out}, nil
}

type bundleFacts struct {
	site                                                            any
	flights, events, recordings, blackbox, radio, findings, weather []fact
}

func bundle(s *Snapshot, id string, hasCSV func(fact) (bool, error)) (map[string]any, error) {
	session, ok := s.find(typeSession, id)
	if !ok {
		return nil, errors.New("unknown session")
	}
	// Python's session dictionary keeps the last payload of a repeated id.
	for _, f := range s.facts[typeSession] {
		if f.ID == id {
			session = f
		}
	}
	joined := joinBundle(s, session)
	blackbox := timedObjects(joined.blackbox, "start")
	for i, f := range joined.blackbox {
		exists, err := hasCSV(f)
		if err != nil {
			return nil, err
		}
		blackbox[i]["has_csv"] = exists
	}
	return map[string]any{"w": s.W, "session": session.object(), "site": joined.site,
		"flights": timedObjects(joined.flights, "flight"), "events": timedObjects(joined.events, "event"),
		"recordings": timedObjects(joined.recordings, "recording"), "blackbox": blackbox,
		"radio": timedObjects(joined.radio, "start"), "findings": objects(joined.findings),
		"weather": objects(joined.weather), "markers": nil, "folder": bundleFolder(joined.recordings, joined.blackbox)}, nil
}
func joinBundle(s *Snapshot, session fact) bundleFacts {
	b := bundleFacts{}
	site, ok := s.find(typeSite, session.SiteID)
	if ok {
		b.site = site.object()
	}
	b.flights = selectFacts(s.facts[typeFlight], func(f fact) bool { return f.SessionID == session.ID })
	sortAt(b.flights)
	flights, recs, arms := bundleLinks(b.flights)
	b.events = selectFacts(s.facts[typeEvent], func(f fact) bool { return flights[f.FlightID] })
	sortAt(b.events)
	b.recordings = selectFacts(s.facts[typeRecording], func(f fact) bool { return f.SessionID == session.ID })
	b.recordings = append(b.recordings, selectFacts(s.facts[typeRecording], func(f fact) bool { return f.SessionID != session.ID && recs[f.ID] })...)
	b.blackbox = selectFacts(s.facts[typeBlackbox], func(f fact) bool { return arms[f.ID] })
	start, end := instant(session.At), instant(session.end())
	b.radio = selectFacts(s.facts[typeRadio], func(f fact) bool {
		return instant(f.At) >= start-600 && instant(f.At) <= end+600 && (!f.contextPresent || (f.Context != nil && *f.Context == "flight"))
	})
	b.findings = selectFacts(s.facts[typeFinding], func(f fact) bool {
		for _, id := range f.About {
			if id == session.ID || flights[id] {
				return true
			}
		}
		return false
	})
	b.weather = selectFacts(s.facts[typeWeather], func(f fact) bool {
		return ok && f.SiteID == site.ID && instant(f.Time) >= start-4200 && instant(f.Time) <= end+600
	})
	return b
}
func bundleLinks(flights []fact) (map[string]bool, map[string]bool, map[string]bool) {
	ids, recs, arms := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, f := range flights {
		ids[f.ID] = true
		for _, r := range f.Recordings {
			recs[r.RecordingID] = true
		}
		for _, a := range f.Arms {
			arms[a.LogID] = true
		}
	}
	return ids, recs, arms
}
func timedObjects(facts []fact, kind string) []map[string]any {
	out := objects(facts)
	for i, f := range facts {
		key := "start"
		if kind == "event" {
			key = "t"
		}
		out[i][key] = instant(f.At)
		switch kind {
		case "flight":
			out[i]["end"] = instant(f.end())
		case "recording":
			_, hex, _ := strings.Cut(f.ID, ":")
			// A sound recording has no video, only its mix.
			if f.Kind == kindSound {
				out[i]["audio_url"] = "/audio/" + hex
				continue
			}
			out[i]["url"] = "/video/" + hex
		}
	}
	return out
}
func bundleFolder(recs, blackbox []fact) any {
	paths := []string{}
	for _, f := range recs {
		paths = append(paths, f.Path)
	}
	for _, f := range blackbox {
		paths = append(paths, f.File.Path)
	}
	for _, p := range paths {
		parts := strings.Split(p, "/")
		if len(parts) > 2 && parts[0] == "flights" && parts[1] != "" {
			return strings.Join(parts[:2], "/")
		}
	}
	return nil
}
func selectFacts(all []fact, keep func(fact) bool) []fact {
	out := []fact{}
	for _, f := range all {
		if keep(f) {
			out = append(out, f)
		}
	}
	return out
}
func sortAt(all []fact) {
	slices.SortStableFunc(all, func(a, b fact) int { return cmp.Compare(a.At, b.At) })
}
func objects(all []fact) []map[string]any {
	out := make([]map[string]any, 0, len(all))
	for _, f := range all {
		out = append(out, f.object())
	}
	return out
}
