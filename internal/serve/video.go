package serve

import (
	"errors"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/clip"
	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	"github.com/mattjoyce/fpv-workbench/internal/resolver"
)

// kindSound is the media.recording kind of a sound recording, which has no video.
const kindSound = "sound"

var recordingHex = regexp.MustCompile(`^[0-9a-f]{12}$`)

// remuxKey is the key the remux command makes entries under, so a clip it made
// is a hit here.
func remuxKey(f fact, tools Tools) (resolver.Key, error) {
	return clip.RemuxKey(f.SHA256, tools.FFmpeg.Version)
}

// served is one kind of file the explorer makes from a recording and streams.
type served struct {
	sound       bool
	contentType string
	// name is the file name http.ServeContent is told.
	name string
	// missing is what a request for no such file is told.
	missing string
	key     func(fact, Tools) (resolver.Key, error)
	job     func(ffmpeg, ffmpegVersion string) clip.Job
}

var (
	servedVideo = served{contentType: "video/mp4", name: "clip.mp4", missing: "no video", key: remuxKey, job: clip.Remux}
	servedSound = served{sound: true, contentType: "audio/mp4", name: "sound.m4a", missing: "no sound", key: mixKey, job: clip.Mix}
)

// mixKey names the stereo mix of a sound recording.
func mixKey(f fact, tools Tools) (resolver.Key, error) {
	return clip.MixKey(f.SHA256, tools.FFmpeg.Version)
}

// recording serves what is made from the recording the path names: the video of
// a clip, or the stereo mix of a sound recording.
func (s *server) recording(w http.ResponseWriter, r *http.Request, kind served) error {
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
	if !ok || (f.Kind == kindSound) != kind.sound || s.store == nil {
		return problem(404, kind.missing)
	}
	if !kind.sound {
		if cleanHash := r.URL.Query().Get("clean"); cleanHash != "" {
			return s.cleanedVideo(w, r, f, cleanHash)
		}
	}
	key, err := kind.key(f, v.Tools)
	if err != nil {
		return err
	}
	hit, err := s.cached(w, r, kind, key)
	if hit || err != nil {
		return err
	}
	return s.makeFile(w, r, kind, f, key, v.Tools.FFmpeg)
}

// cached reads small manifests and streams an open descriptor. It never hashes
// an output, reads the share or takes the worker's heavy slot.
func (s *server) cached(w http.ResponseWriter, r *http.Request, kind served, key resolver.Key) (bool, error) {
	f, m, err := s.openMade(key)
	if f == nil || err != nil {
		return false, err
	}
	defer func() {
		if err := f.Close(); err != nil {
			s.log.Error("media close failed", "error", err)
		}
	}()
	w.Header().Set("Content-Type", kind.contentType)
	w.Header().Set("ETag", `"`+m.OutputSHA256+`"`)
	http.ServeContent(w, r, kind.name, time.Time{}, f)
	return true, nil
}

// openMade opens a made file without hashing it. A nil file with a nil error
// is a miss. A failure that will not change is returned as an error.
func (s *server) openMade(key resolver.Key) (*os.File, jobs.Manifest, error) {
	return clip.Open(s.store, key)
}
