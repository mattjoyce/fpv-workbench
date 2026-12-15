package serve

import (
	"cmp"
	"errors"
	"slices"
	"strings"
)

func sessionList(s *Snapshot) (map[string]any, error) {
	if s == nil {
		return nil, errors.New("Anam not answering")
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
func bundle(s *Snapshot, id string, hasCSV func(fact) (bool, error)) (map[string]any, error) {
	session, ok := s.find(typeSession, id)
	if !ok {
		return nil, errors.New("unknown session")
	}
	var site any
	var siteID string
	if f, ok := s.find(typeSite, session.SiteID); ok {
		site = f.object()
		siteID = f.ID
	}
	flights := selectFacts(s.facts[typeFlight], func(f fact) bool { return f.SessionID == id })
	sortAt(flights)
	fids, recIDs, armIDs := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, f := range flights {
		fids[f.ID] = true
		for _, r := range f.Recordings {
			recIDs[r.RecordingID] = true
		}
		for _, a := range f.Arms {
			armIDs[a.LogID] = true
		}
	}
	events := selectFacts(s.facts[typeEvent], func(f fact) bool { return fids[f.FlightID] })
	sortAt(events)
	recs := selectFacts(s.facts[typeRecording], func(f fact) bool { return f.SessionID == id })
	recs = append(recs, selectFacts(s.facts[typeRecording], func(f fact) bool { return f.SessionID != id && recIDs[f.ID] })...)
	bb := selectFacts(s.facts[typeBlackbox], func(f fact) bool { return armIDs[f.ID] })
	start, end := instant(session.At), instant(session.end())
	radio := selectFacts(s.facts[typeRadio], func(f fact) bool {
		return instant(f.At) >= start-600 && instant(f.At) <= end+600 && (f.Context == nil || *f.Context == "flight")
	})
	findings := selectFacts(s.facts[typeFinding], func(f fact) bool {
		for _, about := range f.About {
			if about == id || fids[about] {
				return true
			}
		}
		return false
	})
	weather := selectFacts(s.facts[typeWeather], func(f fact) bool {
		return siteID != "" && f.SiteID == siteID && instant(f.Time) >= start-4200 && instant(f.Time) <= end+600
	})
	flightObjects := objects(flights)
	for i, f := range flights {
		flightObjects[i]["start"] = instant(f.At)
		flightObjects[i]["end"] = instant(f.end())
	}
	eventObjects := objects(events)
	for i, f := range events {
		eventObjects[i]["t"] = instant(f.At)
	}
	recObjects := objects(recs)
	for i, f := range recs {
		recObjects[i]["start"] = instant(f.At)
		_, hex, _ := strings.Cut(f.ID, ":")
		recObjects[i]["url"] = "/video/" + hex
	}
	bbObjects := objects(bb)
	for i, f := range bb {
		exists, err := hasCSV(f)
		if err != nil {
			return nil, err
		}
		bbObjects[i]["start"] = instant(f.At)
		bbObjects[i]["has_csv"] = exists
	}
	radioObjects := objects(radio)
	for i, f := range radio {
		radioObjects[i]["start"] = instant(f.At)
	}
	var folder any
	paths := []string{}
	for _, f := range recs {
		paths = append(paths, f.Path)
	}
	for _, f := range bb {
		paths = append(paths, f.File.Path)
	}
	for _, p := range paths {
		parts := strings.Split(p, "/")
		if len(parts) > 2 && parts[0] == "flights" && parts[1] != "" {
			folder = strings.Join(parts[:2], "/")
			break
		}
	}
	return map[string]any{"w": s.W, "session": session.object(), "site": site, "flights": flightObjects, "events": eventObjects, "recordings": recObjects, "blackbox": bbObjects, "radio": radioObjects, "findings": objects(findings), "weather": objects(weather), "markers": nil, "folder": folder}, nil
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
