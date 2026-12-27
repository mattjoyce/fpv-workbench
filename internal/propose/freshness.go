package propose

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/mattjoyce/fpv-workbench/internal/anam"
)

// History supplies complete pinned snapshots and ledger history, read only.
type History interface {
	FacetsAt(context.Context, uint64, ...string) (anam.Facets, error)
	Changes(context.Context, uint64) ([]anam.Change, error)
}

// Fresh guards a superset of fpv scripts/anam_submit.py check_state, lines
// 250-339, read on the ThinkPad on 2026-12-18, stricter in the safe direction.
// Compare guarded session facets by facet id, source and content hash at header
// W and current W, then inspect both sides of every intervening event to catch
// reversions and transient or moved members. The
// membership join follows session_members, lines 215-247. Status has no accepted
// batches of its own. Held header validation (lines 341-355) stays with fpv.
// Named identities are also guarded even if their payload lacks session links.
func (p Pending) Fresh(ctx context.Context, reader History, current anam.Facets, session, source string) (bool, error) {
	if p.Watermark == nil || *p.Watermark > current.W {
		return false, nil
	}
	if reader == nil {
		return false, errors.New("anam history reader is unavailable")
	}
	guarded := Types
	if source == SourceRecords {
		guarded = RecordTypes
	}
	types := append(slices.Clone(guarded), TypeBlackbox, TypeRadio, TypeRecording, TypeFlight)
	slices.Sort(types)
	types = slices.Compact(types)
	current.Entries = entriesOfTypes(current.Entries, types)
	previous, err := reader.FacetsAt(ctx, *p.Watermark, types...)
	if err != nil {
		return false, err
	}
	snapshots := map[uint64][]anam.Entry{*p.Watermark: previous.Entries, current.W: current.Entries}
	read := func(w uint64) ([]anam.Entry, error) {
		if entries, ok := snapshots[w]; ok {
			return entries, nil
		}
		got, err := reader.FacetsAt(ctx, w, types...)
		if err != nil {
			return nil, err
		}
		snapshots[w] = got.Entries
		return got.Entries, nil
	}
	if err := validFacets(previous.Entries); err != nil {
		return false, err
	}
	if err := validFacets(current.Entries); err != nil {
		return false, err
	}
	members, err := p.members(slices.Concat(previous.Entries, current.Entries), session, guarded)
	if err != nil {
		return false, err
	}
	before, after := facetStates(previous.Entries, members), facetStates(current.Entries, members)
	if !maps.Equal(before, after) {
		return false, nil
	}
	if current.W == *p.Watermark {
		return true, nil
	}
	return p.freshHistory(ctx, reader, read, current.W, session, guarded, members)
}

func entriesOfTypes(entries []anam.Entry, types []string) []anam.Entry {
	var out []anam.Entry
	for _, e := range entries {
		if slices.Contains(types, e.Type) {
			out = append(out, e)
		}
	}
	return out
}

func (p Pending) freshHistory(ctx context.Context, reader History, read func(uint64) ([]anam.Entry, error), currentW uint64, session string, guarded []string, members map[string]bool) (bool, error) {
	changes, err := reader.Changes(ctx, currentW)
	if err != nil {
		return false, err
	}
	// A pure admission that is never later superseded or tombstoned keeps its
	// exact payload in the current snapshot, so its membership is already visible
	// in members unless a witnessing fact was later superseded or tombstoned.
	// Checking all intervening facet IDs against members first and replaying
	// snapshots only around non-admission changes avoids fetching a timeline
	// snapshot for every unrelated session admitted after the watermark while
	// still catching reversions, retractions, and transient memberships.
	var replays []anam.Change
	changedIDs := map[string]bool{}
	for _, change := range changes {
		if change.Seq <= *p.Watermark || change.Seq > currentW {
			continue
		}
		if members[change.FacetID] {
			return false, nil
		}
		changedIDs[change.FacetID] = true
		if change.Kind != "admitted" {
			replays = append(replays, change)
		}
	}
	for _, change := range replays {
		old, err := read(change.Seq - 1)
		if err != nil {
			return false, err
		}
		now, err := read(change.Seq)
		if err != nil {
			return false, err
		}
		if err := validFacets(old); err != nil {
			return false, err
		}
		if err := validFacets(now); err != nil {
			return false, err
		}
		eventMembers, err := p.members(slices.Concat(old, now), session, guarded)
		if err != nil {
			return false, err
		}
		for fid := range eventMembers {
			if changedIDs[fid] {
				return false, nil
			}
		}
	}
	return true, nil
}

var hashPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

func validFacets(entries []anam.Entry) error {
	seen := map[string]bool{}
	for _, e := range entries {
		if e.FacetID == "" || seen[e.FacetID] || !hashPattern.MatchString(e.ContentHash) {
			return errors.New("anam returned incomplete or duplicate timeline facet identity")
		}
		seen[e.FacetID] = true
	}
	return nil
}

type facetState struct{ source, hash string }

func facetStates(entries []anam.Entry, members map[string]bool) map[string]facetState {
	out := map[string]facetState{}
	for _, e := range entries {
		if members[e.FacetID] {
			out[e.FacetID] = facetState{e.Source, e.ContentHash}
		}
	}
	return out
}

type memberPayload struct {
	ID          string `json:"id"`
	SessionID   string `json:"session_id"`
	FlightID    string `json:"flight_id"`
	LogID       string `json:"log_id"`
	RecordingID string `json:"recording_id"`
	Path        string `json:"path"`
	File        *struct {
		Path string `json:"path"`
	} `json:"file"`
	Target *struct {
		ID string `json:"id"`
	} `json:"target"`
	Arms []struct {
		LogID string `json:"log_id"`
	} `json:"arms"`
	Recordings []struct {
		RecordingID string `json:"recording_id"`
	} `json:"recordings"`
}

type memberFact struct {
	typ string
	p   memberPayload
}

func (p Pending) members(entries []anam.Entry, session string, guarded []string) (map[string]bool, error) {
	facts := make([]memberFact, 0, len(entries)+len(p.lines))
	add := func(typ string, raw json.RawMessage) error {
		var payload memberPayload
		if err := json.Unmarshal(raw, &payload); err != nil {
			return errors.New("anam session membership payload cannot be read")
		}
		facts = append(facts, memberFact{typ, payload})
		return nil
	}
	for _, e := range entries {
		if err := add(e.Type, e.Payload); err != nil {
			return nil, err
		}
	}
	named := map[string]bool{}
	for _, l := range p.lines {
		if err := add(l.typ, l.payload); err != nil {
			return nil, err
		}
		named[l.typ+"\x00"+l.id] = true
	}
	flights, evidence := map[string]bool{}, map[string]bool{}
	folder := "/flights/" + strings.TrimPrefix(session, "session:") + "/"
	inFolder := func(value string) bool { return value != "" && strings.Contains("/"+path.Clean(value)+"/", folder) }
	direct := func(p memberPayload) bool {
		return p.SessionID == session || inFolder(p.Path) || p.File != nil && inFolder(p.File.Path)
	}
	for _, f := range facts {
		if f.typ == TypeFlight && f.p.ID != "" && f.p.SessionID == session {
			flights[f.p.ID] = true
		}
	}
	for _, f := range facts {
		if f.typ == TypeFlight && flights[f.p.ID] {
			for _, a := range f.p.Arms {
				if a.LogID != "" {
					evidence[a.LogID] = true
				}
			}
			for _, r := range f.p.Recordings {
				if r.RecordingID != "" {
					evidence[r.RecordingID] = true
				}
			}
		}
		if slices.Contains([]string{TypeBlackbox, TypeRadio, TypeRecording}, f.typ) && f.p.ID != "" && direct(f.p) {
			evidence[f.p.ID] = true
		}
	}
	members := map[string]bool{}
	for i, e := range entries {
		payload := facts[i].p
		member := named[e.Type+"\x00"+payload.ID] || direct(payload) || evidence[payload.ID] || flights[payload.FlightID] || evidence[payload.LogID] || evidence[payload.RecordingID] || e.Type == TypePlacement && payload.Target != nil && evidence[payload.Target.ID]
		if slices.Contains(guarded, e.Type) && member {
			members[e.FacetID] = true
		}
	}
	return members, nil
}
