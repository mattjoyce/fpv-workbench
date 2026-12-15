package serve

import (
	"errors"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	"github.com/mattjoyce/fpv-workbench/internal/resolver"
)

var recordingHex = regexp.MustCompile(`^[0-9a-f]{12}$`)

func remuxKey(f fact, tools Tools) (resolver.Key, error) {
	k := resolver.Key{Source: f.SHA256, Job: "clip-remux", Version: "1", Tools: map[string]string{"ffmpeg": tools.FFmpeg.Version}}
	_, err := k.Path()
	return k, err
}
func (s *server) video(w http.ResponseWriter, r *http.Request) error {
	v := s.views.value.Load()
	if v.Snap == nil {
		return errors.New("Anam not answering") //nolint:staticcheck // Anam is the service's proper name.
	}
	parts := strings.Split(r.URL.Path, "/")
	hex := parts[len(parts)-1]
	if !recordingHex.MatchString(hex) {
		return problem(400, "bad id")
	}
	f, ok := v.Snap.find(typeRecording, "rec:"+hex)
	if !ok || s.store == nil {
		return problem(404, "no video")
	}
	key, err := remuxKey(f, v.Tools)
	if err != nil {
		return err
	}
	hit, err := s.cachedVideo(w, r, key)
	if hit || err != nil {
		return err
	}
	return s.makeVideo(w, r, f, key, v.Tools.FFmpeg)
}

// cachedVideo reads small manifests and streams an open descriptor. It never
// hashes an output, reads the share or takes the worker's heavy slot.
func (s *server) cachedVideo(w http.ResponseWriter, r *http.Request, key resolver.Key) (bool, error) {
	f, m, err := s.openVideo(key)
	if f == nil || err != nil {
		return false, err
	}
	defer func() {
		if err := f.Close(); err != nil {
			s.log.Error("video close failed", "error", err)
		}
	}()
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("ETag", `"`+m.OutputSHA256+`"`)
	http.ServeContent(w, r, "clip.mp4", time.Time{}, f)
	return true, nil
}

// openVideo opens a made clip without hashing it. A nil file with a nil error
// is a miss. A failure that will not change is returned as an error.
func (s *server) openVideo(key resolver.Key) (*os.File, jobs.Manifest, error) {
	m, err := s.store.Lookup(key)
	if cacheMissing(err) {
		return nil, m, nil
	}
	if err != nil {
		return nil, m, err
	}
	if m.Result == "failed" {
		if m.Retryable {
			return nil, m, nil
		}
		return nil, m, errors.New(m.Reason)
	}
	if m.OutputSHA256 == "" {
		return nil, m, nil
	}
	f, err := s.store.OpenOutput(key)
	if errors.Is(err, os.ErrNotExist) {
		return nil, m, nil
	}
	if err != nil {
		return nil, m, err
	}
	info, err := f.Stat()
	if err != nil || info.Size() != m.OutputBytes {
		return nil, m, errors.Join(err, f.Close())
	}
	return f, m, nil
}
