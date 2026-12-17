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

type lanesResponse struct {
	Schema string         `json:"schema"`
	ID     string         `json:"id"`
	BinS   int            `json:"bin_s"`
	Lanes  []quality.Lane `json:"lanes"`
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
		lanes, err := s.recordingLanes(f, view.Tools)
		if err != nil {
			return laneError(err)
		}
		return sendLaneValues(w, r, id, lanes)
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
func (s *server) recordingLanes(f fact, tools Tools) ([]quality.Lane, error) {
	if s.store == nil || tools.FFmpeg.Version == "" {
		return nil, problem(404, "no cached lanes")
	}
	lanes := []quality.Lane{}
	found := false
	for _, kind := range []string{traces.KindPicture, traces.KindVideo} {
		key := extract.TraceKey(kind, f.SHA256, tools.FFmpeg.Version)
		file, err := s.cachedTraces(key, "no cached lanes")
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
			if log.Index != 1 {
				continue
			}
			found = true
			part, err := quality.Bin(kind, log)
			if err != nil {
				return nil, err
			}
			lanes = append(lanes, part...)
		}
	}
	if !found {
		return nil, problem(404, "no cached lanes")
	}
	return lanes, nil
}

func sendLaneValues(w http.ResponseWriter, r *http.Request, id string, lanes []quality.Lane) error {
	b, err := json.Marshal(lanesResponse{quality.Schema, id, 1, lanes})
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
