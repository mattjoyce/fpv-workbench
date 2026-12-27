package serve

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/resolver"
)

func queryID(r *http.Request) (string, error) {
	var id string
	for _, value := range r.URL.Query()["id"] {
		if value != "" {
			id = value
		}
	}
	if id == "" {
		return "", errors.New("missing id")
	}
	return id, nil
}
func (s *server) sessions(w http.ResponseWriter, r *http.Request) error {
	v := s.views.value.Load()
	out, err := sessionList(v.Snap)
	if err != nil {
		return err
	}
	return sendJSON(w, r, 200, out)
}
func (s *server) session(w http.ResponseWriter, r *http.Request) error {
	v := s.views.value.Load()
	id, err := queryID(r)
	if err != nil {
		return err
	}
	// A log whose cache cannot be read has no csv. It does not fail the session.
	out, err := bundle(v.Snap, id, func(f fact) (bool, error) {
		exists, err := s.hasCSV(f, v.Tools)
		if err != nil {
			s.log.Error("has_csv unavailable", "id", f.ID, "error", err)
			return false, nil
		}
		return exists, nil
	})
	if err != nil {
		return err
	}
	if folder, ok := out["folder"].(string); ok && s.cfg.DataRoot != "" {
		markers, err := readMarkers(s.cfg.DataRoot, folder)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			s.log.Error("site markers unavailable", "error", err)
		}
		out["markers"] = markers
	}
	s.attachCleanedVersions(out)
	return sendJSON(w, r, 200, out)
}
func readMarkers(root, folder string) (any, error) {
	return config.Within("site markers", 3*time.Second, func() (any, error) {
		path, err := resolver.Evidence(root, folder+"/evidence/site_markers.json")
		if err != nil {
			return nil, err
		}
		b, err := os.ReadFile(path) //nolint:gosec,nolintlint // Evidence resolves symlinks and checks that this regular file is under the data root.
		if err != nil {
			return nil, err
		}
		var v any
		if err := json.Unmarshal(b, &v); err != nil {
			return nil, err
		}
		return v, nil
	})
}
func apiPath(path string) string { return strings.Replace(path, "/api/v1/", "/api/", 1) }
