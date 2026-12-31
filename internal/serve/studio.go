package serve

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/clean"
	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/grade"
	"github.com/mattjoyce/fpv-workbench/internal/resolver"
	"github.com/mattjoyce/fpv-workbench/internal/video"
)

const (
	maxStudioRequestBytes = 256 << 10
	previewConcurrency    = 2
)

var safeProfileID = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

type profileResponse struct {
	clean.Profile
	Builtin        bool   `json:"builtin"`
	SettingsDigest string `json:"settings_digest"`
}

func builtinIDSet() map[string]bool {
	ids := grade.IDs()
	set := make(map[string]bool, len(ids))
	for _, id := range ids {
		set[id] = true
	}
	return set
}

func (s *server) profilesWritable() bool {
	if strings.TrimSpace(s.cfg.ProfilesDir) == "" {
		return false
	}
	if err := os.MkdirAll(s.cfg.ProfilesDir, 0o750); err != nil {
		return false
	}
	f, err := os.CreateTemp(s.cfg.ProfilesDir, ".wb-writecheck-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

func (s *server) profilesAPI(w http.ResponseWriter, r *http.Request) error {
	path := r.URL.Path
	if path == "/api/v2/profiles" {
		switch r.Method {
		case http.MethodGet, http.MethodHead:
			return s.listProfiles(w, r)
		case http.MethodPost:
			return s.saveProfile(w, r)
		default:
			w.Header().Set("Allow", "GET, HEAD, POST")
			return problem(http.StatusMethodNotAllowed, "method not allowed")
		}
	}
	if strings.HasPrefix(path, "/api/v2/profiles/") {
		if r.Method != http.MethodDelete {
			w.Header().Set("Allow", "DELETE")
			return problem(http.StatusMethodNotAllowed, "method not allowed")
		}
		id := strings.TrimPrefix(path, "/api/v2/profiles/")
		return s.deleteProfile(w, r, id)
	}
	return problem(http.StatusNotFound, "not found")
}

func (s *server) listProfiles(w http.ResponseWriter, r *http.Request) error {
	profiles, err := clean.LoadProfiles(s.cfg.ProfilesDir)
	if err != nil {
		return err
	}
	builtins := builtinIDSet()
	items := make([]profileResponse, 0, len(profiles))
	for _, p := range profiles {
		items = append(items, profileResponse{
			Profile:        p,
			Builtin:        builtins[p.ID],
			SettingsDigest: p.SettingsDigest(),
		})
	}
	return sendJSON(w, r, http.StatusOK, map[string]any{
		"profiles": items,
		"writable": s.profilesWritable(),
	})
}

func (s *server) saveProfile(w http.ResponseWriter, r *http.Request) error {
	if strings.TrimSpace(s.cfg.ProfilesDir) == "" {
		return problem(http.StatusBadRequest, "profiles_dir is not configured")
	}
	p := clean.DefaultProfileValues()
	if err := decodeJSONBody(r, &p); err != nil {
		return problem(http.StatusBadRequest, err.Error())
	}
	p.ID = strings.TrimSpace(p.ID)
	if p.Label == "" {
		p.Label = p.ID
	}
	if p.Grade.ID == "" {
		p.Grade.ID = p.ID
	}
	if p.Grade.Label == "" {
		p.Grade.Label = p.Label
	}
	if err := p.Validate(); err != nil {
		return problem(http.StatusBadRequest, err.Error())
	}
	if builtinIDSet()[p.ID] {
		return problem(http.StatusConflict, "cannot overwrite built-in profile; choose a new ID with Save As")
	}
	if _, err := clean.SaveProfile(s.cfg.ProfilesDir, p); err != nil {
		return err
	}
	return sendJSON(w, r, http.StatusOK, profileResponse{
		Profile:        p,
		Builtin:        false,
		SettingsDigest: p.SettingsDigest(),
	})
}

func (s *server) deleteProfile(w http.ResponseWriter, r *http.Request, id string) error {
	if strings.TrimSpace(s.cfg.ProfilesDir) == "" {
		return problem(http.StatusBadRequest, "profiles_dir is not configured")
	}
	if !safeProfileID.MatchString(id) || strings.Contains(id, "..") || strings.HasSuffix(id, ".") {
		return problem(http.StatusBadRequest, "invalid profile id")
	}
	if builtinIDSet()[id] {
		return problem(http.StatusConflict, "cannot delete built-in profile")
	}
	root, err := os.OpenRoot(s.cfg.ProfilesDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return problem(http.StatusNotFound, "profile not found")
		}
		return err
	}
	defer func() { _ = root.Close() }()
	if err := root.Remove(id + ".json"); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return problem(http.StatusNotFound, "profile not found")
		}
		return err
	}
	return sendJSON(w, r, http.StatusOK, map[string]string{"deleted": id})
}

type previewFrameRequest struct {
	Recording string        `json:"recording"`
	T         float64       `json:"t"`
	Profile   clean.Profile `json:"profile"`
}

type previewClipRequest struct {
	Recording string        `json:"recording"`
	StartS    float64       `json:"start_s"`
	DurationS float64       `json:"duration_s"`
	Profile   clean.Profile `json:"profile"`
}

func (s *server) studioAPI(w http.ResponseWriter, r *http.Request) error {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		return problem(http.StatusMethodNotAllowed, "method not allowed")
	}
	switch r.URL.Path {
	case "/api/v2/studio/preview-frame":
		return s.previewFrame(w, r)
	case "/api/v2/studio/preview-clip":
		return s.previewClip(w, r)
	default:
		return problem(http.StatusNotFound, "not found")
	}
}

func (s *server) previewFrame(w http.ResponseWriter, r *http.Request) error {
	req := previewFrameRequest{Profile: clean.DefaultProfileValues()}
	if err := decodeJSONBody(r, &req); err != nil {
		return problem(http.StatusBadRequest, err.Error())
	}
	prof := normalizePreviewProfile(req.Profile)
	if err := prof.Validate(); err != nil {
		return problem(http.StatusBadRequest, err.Error())
	}
	inputPath, source, tools, err := s.resolveStudioClip(req.Recording)
	if err != nil {
		return err
	}
	release, err := s.acquirePreviewSlot(r.Context())
	if err != nil {
		return err
	}
	defer release()

	workers := max(1, min(runtime.NumCPU(), 4))
	cfg, err := prof.ToConfig(s.effectiveCleanEncoder(), workers, 45*time.Second)
	if err != nil {
		return problem(http.StatusBadRequest, err.Error())
	}
	fp, err := clean.PreviewFrame(r.Context(), tools, inputPath, req.T, nil, cfg, s.previewCache)
	if err != nil {
		return err
	}
	return sendJSON(w, r, http.StatusOK, map[string]any{
		"width":               fp.Width,
		"height":              fp.Height,
		"duration_s":          fp.DurationS,
		"t":                   fp.TimestampS,
		"frames":              fp.Frames,
		"osd_cells":           fp.OSDCells,
		"osd_static_cells":    fp.OSDStaticCells,
		"rainbow_rows_healed": fp.RainbowRows,
		"elapsed_ms":          fp.ElapsedMs,
		"settings_digest":     prof.SettingsDigest(),
		"source":              source,
		"before_data_url":     "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(fp.BeforeJPEG),
		"after_data_url":      "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(fp.AfterJPEG),
	})
}

func (s *server) previewClip(w http.ResponseWriter, r *http.Request) error {
	req := previewClipRequest{Profile: clean.DefaultProfileValues(), DurationS: 5.0}
	if err := decodeJSONBody(r, &req); err != nil {
		return problem(http.StatusBadRequest, err.Error())
	}
	prof := normalizePreviewProfile(req.Profile)
	if err := prof.Validate(); err != nil {
		return problem(http.StatusBadRequest, err.Error())
	}
	if req.StartS < 0 {
		req.StartS = 0
	}
	if req.DurationS <= 0 {
		req.DurationS = 5.0
	}
	if req.DurationS < 1.0 {
		req.DurationS = 1.0
	}
	if req.DurationS > 10.0 {
		req.DurationS = 10.0
	}
	inputPath, _, tools, err := s.resolveStudioClip(req.Recording)
	if err != nil {
		return err
	}
	release, err := s.acquirePreviewSlot(r.Context())
	if err != nil {
		return err
	}
	defer release()

	workers := max(1, min(runtime.NumCPU(), 4))
	enc := s.effectiveCleanEncoder()
	cfg, err := prof.ToConfig(enc, workers, 2*time.Minute)
	if err != nil {
		return problem(http.StatusBadRequest, err.Error())
	}
	cfg.StartS = req.StartS
	cfg.DurationS = req.DurationS

	tmp, err := os.CreateTemp("", "wb-studio-preview-*.mp4")
	if err != nil {
		return err
	}
	outPath := tmp.Name()
	_ = tmp.Close()
	defer func() { _ = os.Remove(outPath) }()

	rep, err := clean.PreviewClip(r.Context(), tools, inputPath, outPath, nil, cfg, s.previewCache)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(outPath) //nolint:gosec // Temp file created by os.CreateTemp above.
	if err != nil {
		return err
	}
	w.Header().Set("X-Preview-Elapsed-Ms", strconv.FormatInt(rep.ElapsedMs, 10))
	w.Header().Set("X-Preview-Frames", strconv.Itoa(rep.Frames))
	w.Header().Set("X-Preview-Encoder", rep.Encoder)
	w.Header().Set("X-Settings-Digest", prof.SettingsDigest())
	return send(w, r, http.StatusOK, "video/mp4", data)
}

func normalizePreviewProfile(p clean.Profile) clean.Profile {
	if strings.TrimSpace(p.ID) == "" || p.ID == "original" {
		p.ID = "preview"
	}
	if strings.TrimSpace(p.Label) == "" {
		p.Label = "Preview"
	}
	if strings.TrimSpace(p.Mode) == "" {
		p.Mode = "full"
	}
	if p.FocalPx == 0 {
		p.FocalPx = clean.DefaultConfig().FocalPx
	}
	if p.LumaLo == 0 && p.LumaHi == 0 {
		d := clean.DefaultConfig()
		p.LumaLo, p.LumaHi = d.LumaLo, d.LumaHi
	}
	return p
}

func (s *server) effectiveCleanEncoder() string {
	if s.cfg.CleanEncoder != "" {
		return s.cfg.CleanEncoder
	}
	return "x264"
}

func (s *server) acquirePreviewSlot(ctx context.Context) (func(), error) {
	if s.previewSem == nil {
		return func() {}, nil
	}
	select {
	case s.previewSem <- struct{}{}:
		return func() { <-s.previewSem }, nil
	case <-ctx.Done():
		return nil, problem(http.StatusServiceUnavailable, "preview cancelled while waiting for slot")
	}
}

func (s *server) resolveStudioClip(recID string) (inputPath, source string, tools video.Tools, err error) {
	v := s.views.value.Load()
	if v.Snap == nil {
		return "", "", video.Tools{}, problem(http.StatusServiceUnavailable, "Anam not answering")
	}
	hexID := strings.TrimPrefix(strings.TrimSpace(recID), "rec:")
	if !recordingHex.MatchString(hexID) {
		return "", "", video.Tools{}, problem(http.StatusBadRequest, "bad recording id")
	}
	f, ok := v.Snap.find(typeRecording, "rec:"+hexID)
	if !ok || f.Kind == kindSound {
		return "", "", video.Tools{}, problem(http.StatusNotFound, "no video recording")
	}
	ffmpegPath := v.Tools.FFmpeg.Path
	if ffmpegPath == "" {
		ffmpegPath = s.cfg.FFmpeg
	}
	ffprobePath := s.cfg.FFprobe
	if ffprobePath == "" {
		ffprobePath = "ffprobe"
	}
	tools = video.Tools{FFmpeg: ffmpegPath, FFprobe: ffprobePath}

	// Prefer cached NVMe remux so Studio never spins up the array unnecessarily.
	if s.store != nil && v.Tools.FFmpeg.Version != "" && s.cfg.CacheDir != "" {
		if key, kerr := remuxKey(f, v.Tools); kerr == nil {
			if file, _, oerr := s.openMade(key); oerr == nil && file != nil {
				_ = file.Close()
				if rel, perr := key.Path(); perr == nil {
					return filepath.Join(s.cfg.CacheDir, rel, "output"), "cache", tools, nil
				}
			}
		}
	}
	evPath, err := config.Within("clip source", 3*time.Second, func() (string, error) {
		return resolver.Evidence(s.cfg.DataRoot, f.Path)
	})
	if err != nil {
		if errors.Is(err, config.ErrNotAnswering) {
			return "", "", video.Tools{}, problem(http.StatusServiceUnavailable, err.Error())
		}
		return "", "", video.Tools{}, problem(http.StatusNotFound, "clip source unavailable")
	}
	return evPath, "evidence", tools, nil
}

func decodeJSONBody(r *http.Request, dst any) error {
	defer func() { _ = r.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxStudioRequestBytes+1))
	if err != nil {
		return fmt.Errorf("read request body: %w", err)
	}
	if len(raw) > maxStudioRequestBytes {
		return errors.New("request body too large")
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return errors.New("empty request body")
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("invalid JSON: %w", err)
	}
	return nil
}
