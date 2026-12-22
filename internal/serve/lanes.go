package serve

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/mattjoyce/fpv-workbench/internal/extract"
	"github.com/mattjoyce/fpv-workbench/internal/quality"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

type recordingBasis struct {
	Baseline string                `json:"baseline_basis"`
	Clips    []string              `json:"baseline_clips"`
	Note     string                `json:"baseline_note,omitempty"`
	Skipped  []quality.Unavailable `json:"skipped,omitempty"`
}

type lanesResponse struct {
	Basis  *recordingBasis `json:"basis,omitempty"`
	Schema string          `json:"schema"`
	ID     string          `json:"id"`
	BinS   int             `json:"bin_s"`
	Lanes  []quality.Lane  `json:"lanes"`
}

func (s *server) lanes(w http.ResponseWriter, r *http.Request) error {
	id, err := queryID(r)
	if err != nil {
		return problem(400, "missing id")
	}
	view := s.views.value.Load()
	if view.Snap == nil {
		return errors.New("Anam not answering") //nolint:staticcheck // Anam is the service's proper name.
	}
	if f, ok := view.Snap.find(typeRecording, id); ok {
		basis := &recordingBasis{}
		lanes, err := s.recordingLanes(f, view.Tools, view.Snap, basis)
		if err != nil {
			return laneError(err)
		}
		return sendLaneValues(w, r, id, lanes, basis)
	}
	for _, typ := range []string{typeRadio, typeBlackbox} {
		f, ok := view.Snap.find(typ, id)
		if !ok {
			continue
		}
		if s.store == nil || typ == typeBlackbox && view.Tools.Decoder.Version == "" {
			break
		}
		key, err := telemetryKey(f, typ, view.Tools)
		if err != nil {
			return err
		}
		file, err := s.cachedTraces(key, "no cached lanes")
		if err != nil {
			return err
		}
		index := f.LogIndex
		if index == 0 || typ == typeRadio {
			index = 1
		}
		for _, log := range file.Logs {
			if log.Index != index {
				continue
			}
			return sendLanes(w, r, id, file.Kind, log)
		}
	}
	return problem(404, "no cached lanes")
}

func sendLanes(w http.ResponseWriter, r *http.Request, id, kind string, log traces.Log) error {
	lanes, err := quality.Bin(kind, log)
	if err != nil {
		return laneError(err)
	}
	return sendLaneValues(w, r, id, lanes)
}

func laneError(err error) error {
	if errors.Is(err, quality.ErrClock) {
		return problem(422, "cached trace has an unusable clock")
	}
	return err
}

// A recording can have either job cached independently. Each available trace
// contributes its own lanes, and no missing or failed job is started here.
func (s *server) recordingLanes(f fact, tools Tools, snap *Snapshot, basis *recordingBasis) ([]quality.Lane, error) {
	if s.store == nil || tools.FFmpeg.Version == "" {
		return nil, problem(404, "no cached lanes")
	}
	logs, err := s.recordingLogs(f, tools)
	if err != nil {
		return nil, err
	}
	lanes := []quality.Lane{}
	for _, kind := range []string{traces.KindPicture, traces.KindVideo} {
		if log := logs[kind]; log != nil {
			part, err := quality.Bin(kind, *log)
			if err != nil {
				return nil, err
			}
			lanes = append(lanes, part...)
		}
	}
	if len(logs) == 0 {
		return nil, problem(404, "no cached lanes")
	}
	breakup, err := s.recordingBreakup(f, tools, snap, logs, basis)
	if err != nil {
		return nil, err
	}
	return append(lanes, breakup...), nil
}

func (s *server) recordingBreakup(f fact, tools Tools, snap *Snapshot, logs map[string]*traces.Log, basis *recordingBasis) ([]quality.Lane, error) {
	if pic := logs[traces.KindPicture]; pic != nil {
		c, err := quality.PictureClip(f.ID, *pic, logs[traces.KindVideo])
		if err != nil {
			return nil, err
		}
		params := quality.DefaultParams()
		results, err := quality.Analyze([]quality.Clip{c}, params)
		if err != nil {
			return nil, err
		}
		if results[0].ProvisionalFailShare > params.FallbackFailShare {
			clips := []quality.Clip{c}
			for _, sister := range recordingPeers(snap, f) {
				if sister.ID == f.ID {
					continue
				}
				other, err := s.recordingLogs(sister, tools)
				if err != nil {
					basis.Skipped = append(basis.Skipped, quality.Unavailable{ID: sister.ID, Reason: err.Error()})
					continue
				}
				if p := other[traces.KindPicture]; p != nil {
					d, err := quality.PictureClip(sister.ID, *p, other[traces.KindVideo])
					if err != nil {
						basis.Skipped = append(basis.Skipped, quality.Unavailable{ID: sister.ID, Reason: err.Error()})
						continue
					}
					if d.Recorder == c.Recorder {
						clips = append(clips, d)
					}
				} else {
					basis.Skipped = append(basis.Skipped, quality.Unavailable{ID: sister.ID, Reason: "no cached picture log"})
				}
			}
			results, err = quality.Analyze(clips, params)
			if err != nil {
				return nil, err
			}
		}
		for _, result := range results {
			if result.ID == f.ID {
				basis.Baseline, basis.Clips, basis.Note = result.BaselineBasis, result.BaselineClips, result.BaselineNote
				return quality.BreakupLanes(result), nil
			}
		}
	}
	return nil, nil
}

// recordingPeers follows the bundle's direct and flight-linked membership.
// With multiple inferred sessions and no explicit session, do not guess.
func recordingPeers(snap *Snapshot, f fact) []fact {
	if snap == nil {
		return nil
	}
	sessionID := f.SessionID
	if sessionID == "" {
		for _, flight := range snap.facts[typeFlight] {
			for _, rec := range flight.Recordings {
				if rec.RecordingID == f.ID {
					if sessionID != "" && sessionID != flight.SessionID {
						return nil
					}
					sessionID = flight.SessionID
				}
			}
		}
	}
	if sessionID == "" {
		return nil
	}
	flights := selectFacts(snap.facts[typeFlight], func(f fact) bool { return f.SessionID == sessionID })
	_, ids, _ := bundleLinks(flights)
	return selectFacts(snap.facts[typeRecording], func(f fact) bool { return f.Kind != kindSound && (f.SessionID == sessionID || ids[f.ID]) })
}

func (s *server) recordingLogs(f fact, tools Tools) (map[string]*traces.Log, error) {
	logs := map[string]*traces.Log{}
	for _, kind := range []string{traces.KindPicture, traces.KindVideo} {
		file, err := s.cachedTraces(extract.TraceKey(kind, f.SHA256, tools.FFmpeg.Version), "no cached lanes")
		var he httpError
		if errors.As(err, &he) && he.code == 404 {
			continue
		}
		if err != nil {
			return nil, err
		}
		if file.Kind != kind {
			return nil, errors.New("recording trace kind differs from cache key")
		}
		for _, log := range file.Logs {
			if log.Index == 1 {
				logs[kind] = &log
				break
			}
		}
	}
	return logs, nil
}

func sendLaneValues(w http.ResponseWriter, r *http.Request, id string, lanes []quality.Lane, bases ...*recordingBasis) error {
	var basis *recordingBasis
	if len(bases) > 0 && bases[0].Baseline != "" {
		basis = bases[0]
	}
	b, err := json.Marshal(lanesResponse{Schema: quality.Schema, ID: id, BinS: 1, Lanes: lanes, Basis: basis})
	if err != nil {
		return err
	}
	etag := fmt.Sprintf(`"%x"`, sha256.Sum256(b))
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "no-cache")
	if matchesETag(r.Header.Values("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return nil
	}
	return send(w, r, 200, "application/json", b)
}

// GET validators use weak comparison even though the representation has a
// strong content digest. Accept a list and the wildcard as HTTP specifies.
func matchesETag(values []string, etag string) bool {
	for _, value := range values {
		for _, candidate := range strings.Split(value, ",") {
			candidate = strings.TrimSpace(candidate)
			if candidate == "*" || strings.TrimPrefix(candidate, "W/") == etag {
				return true
			}
		}
	}
	return false
}
