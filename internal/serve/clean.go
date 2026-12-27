package serve

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/clean"
	"github.com/mattjoyce/fpv-workbench/internal/clip"
	"github.com/mattjoyce/fpv-workbench/internal/jobs"
)

// videoVersion is one cached cleaned version of a recording shown in the explorer's dropdown.
type videoVersion struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	URL   string `json:"url"`
}

func (s *server) attachCleanedVersions(out map[string]any) {
	if s.store == nil {
		return
	}
	recs, ok := out["recordings"].([]map[string]any)
	if !ok || len(recs) == 0 {
		return
	}
	entries, err := s.store.ListJob(clip.CleanJob)
	if err != nil {
		s.log.Error("cleaned versions unavailable", "error", err)
		return
	}
	if len(entries) == 0 {
		return
	}
	profiles, err := clean.LoadProfiles(s.cfg.ProfilesDir)
	if err != nil {
		s.log.Error("cleaner profiles unavailable; using built-ins", "error", err)
		profiles = clean.Builtins()
	}
	labelByID := make(map[string]string, len(profiles))
	digestByID := make(map[string]string, len(profiles))
	orderByID := make(map[string]int, len(profiles))
	for i, p := range profiles {
		labelByID[p.ID] = p.Label
		digestByID[p.ID] = p.SettingsDigest()
		orderByID[p.ID] = i
	}
	bySource := map[string][]jobs.Entry{}
	for _, e := range entries {
		bySource[e.Manifest.Source] = append(bySource[e.Manifest.Source], e)
	}
	for _, rec := range recs {
		if kind, _ := rec["kind"].(string); kind == kindSound {
			continue
		}
		sha, _ := rec["sha256"].(string)
		id, _ := rec["id"].(string)
		_, hexID, ok := strings.Cut(id, ":")
		if !ok || sha == "" {
			continue
		}
		matched := bySource[strings.ToLower(sha)]
		if len(matched) == 0 {
			continue
		}
		vers := selectCleanedVersions(hexID, matched, labelByID, digestByID, orderByID)
		if len(vers) > 0 {
			rec["versions"] = vers
		}
	}
}

func selectCleanedVersions(recHex string, entries []jobs.Entry, labelByID, digestByID map[string]string, orderByID map[string]int) []videoVersion {
	bestByProfile := map[string]jobs.Entry{}
	for _, e := range entries {
		pid := e.Manifest.Tools["profile"]
		if pid == "" || pid == "original" {
			continue
		}
		cur, exists := bestByProfile[pid]
		if !exists || betterCleanEntry(e, cur, digestByID[pid]) {
			bestByProfile[pid] = e
		}
	}
	vers := make([]videoVersion, 0, len(bestByProfile))
	for pid, e := range bestByProfile {
		label := labelByID[pid]
		if label == "" {
			label = pid
		}
		vers = append(vers, videoVersion{
			ID:    pid,
			Label: label,
			URL:   "/video/" + recHex + "?clean=" + e.Hash,
		})
	}
	slices.SortFunc(vers, func(a, b videoVersion) int {
		oa, oka := orderByID[a.ID]
		ob, okb := orderByID[b.ID]
		switch {
		case oka && okb:
			return cmp.Compare(oa, ob)
		case oka:
			return -1
		case okb:
			return 1
		default:
			return cmp.Compare(a.ID, b.ID)
		}
	})
	return vers
}

// betterCleanEntry prefers an entry matching the active profile's settings
// digest, then the newest manifest modification time, then a deterministic hash tie-break.
func betterCleanEntry(cand, cur jobs.Entry, wantDigest string) bool {
	candMatch := wantDigest != "" && cand.Manifest.Tools["settings"] == wantDigest
	curMatch := wantDigest != "" && cur.Manifest.Tools["settings"] == wantDigest
	if candMatch != curMatch {
		return candMatch
	}
	if !cand.ModTime.Equal(cur.ModTime) {
		return cand.ModTime.After(cur.ModTime)
	}
	return cand.Hash > cur.Hash
}

// cleanedVideo serves an already-cached cleaned MP4 by entry hash. It never
// triggers a clean job, never reads the share, and never takes the heavy slot.
func (s *server) cleanedVideo(w http.ResponseWriter, r *http.Request, f fact, hash string) error {
	if len(hash) != 2*sha256.Size || hash != strings.ToLower(hash) {
		return problem(400, "bad clean version")
	}
	if _, err := hex.DecodeString(hash); err != nil {
		return problem(400, "bad clean version")
	}
	file, m, err := s.store.OpenByHash(clip.CleanJob, hash)
	if errors.Is(err, os.ErrNotExist) {
		return problem(404, "no cleaned video")
	}
	if err != nil {
		return err
	}
	defer func() {
		if err := file.Close(); err != nil {
			s.log.Error("cleaned video close failed", "error", err)
		}
	}()
	if !strings.EqualFold(m.Source, f.SHA256) {
		return problem(404, "no cleaned video")
	}
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("ETag", `"`+m.OutputSHA256+`"`)
	http.ServeContent(w, r, "clip.mp4", time.Time{}, file)
	return nil
}
