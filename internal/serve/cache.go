package serve

import (
	"bytes"
	"errors"
	"net/http"
	"os"

	"github.com/mattjoyce/fpv-workbench/internal/extract"
	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	"github.com/mattjoyce/fpv-workbench/internal/resolver"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

func telemetryKey(f fact, typ string, tools Tools) (resolver.Key, error) {
	kind := traces.KindRadio
	if typ == typeBlackbox {
		kind = traces.KindBlackbox
		if tools.Decoder.Version == "" {
			return resolver.Key{}, errors.New("decoder unavailable")
		}
	}
	k := extract.TraceKey(kind, f.File.SHA256, tools.Decoder.Version)
	_, err := k.Path()
	return k, err
}
func cacheMissing(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, jobs.ErrDamaged)
}
func (s *server) hasCSV(f fact, tools Tools) (bool, error) {
	if s.store == nil || tools.Decoder.Version == "" {
		return false, nil
	}
	key, err := telemetryKey(f, typeBlackbox, tools)
	if err != nil {
		return false, err
	}
	m, err := s.store.Lookup(key)
	if cacheMissing(err) {
		return false, nil
	}
	return err == nil && m.Result == "ok" && m.OutputSHA256 != "", err
}
func (s *server) telemetry(w http.ResponseWriter, r *http.Request, typ string) error {
	v := s.views.value.Load()
	if v.Snap == nil {
		return errors.New("Anam not answering") //nolint:staticcheck // Anam is the service's proper name.
	}
	id, err := queryID(r)
	if err != nil {
		return err
	}
	message := "no decoded log"
	if typ == typeRadio {
		message = "no radio log"
	}
	f, ok := v.Snap.find(typ, id)
	if !ok || s.store == nil {
		return problem(404, message)
	}
	key, err := telemetryKey(f, typ, v.Tools)
	if err != nil {
		if typ == typeBlackbox && v.Tools.Decoder.Version == "" {
			return problem(404, message)
		}
		return err
	}
	file, err := s.cachedTraces(key, message)
	if err != nil {
		return err
	}
	index := f.LogIndex
	if index == 0 {
		index = 1
	}
	if typ == typeRadio {
		index = 1
	}
	for _, l := range file.Logs {
		if l.Index == index {
			var out map[string]any
			if typ == typeBlackbox {
				out, err = thinBlackbox(id, f.At, l)
			} else {
				out, err = radioSeries(id, f.At, l)
			}
			if err != nil {
				return err
			}
			return sendJSON(w, r, 200, out)
		}
	}
	return problem(404, message)
}

func (s *server) cachedTraces(key resolver.Key, message string) (traces.File, error) {
	m, err := s.store.Lookup(key)
	if cacheMissing(err) {
		return traces.File{}, problem(404, message)
	}
	if err != nil {
		return traces.File{}, err
	}
	if m.Result != "ok" {
		return traces.File{}, problem(404, message)
	}
	b, err := s.store.ReadVerified(key)
	if cacheMissing(err) {
		return traces.File{}, problem(404, message)
	}
	if err != nil {
		return traces.File{}, err
	}
	return traces.Read(bytes.NewReader(b))
}
