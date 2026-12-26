package serve

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	"github.com/mattjoyce/fpv-workbench/internal/testutil/audiotest"
	"github.com/mattjoyce/fpv-workbench/internal/video"
)

const soundID = "rec:eeeeeeeeeeee"

// soundRig serves one synthetic Zoom recording through the real ffmpeg.
type soundRig struct {
	srv          *server
	root, ffmpeg string
}

func newSoundRig(t *testing.T, wav []byte, digest string) *soundRig {
	t.Helper()
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg unavailable")
	}
	path, version, err := video.Version(context.Background(), ffmpeg)
	if err != nil {
		t.Fatal(err)
	}
	root, cache := t.TempDir(), filepath.Join(t.TempDir(), "cache")
	if err := os.WriteFile(filepath.Join(root, "zoom.WAV"), wav, 0o600); err != nil {
		t.Fatal(err)
	}
	if digest == "" {
		digest = fmt.Sprintf("%x", sha256.Sum256(wav))
	}
	store, err := jobs.Open(cache)
	if err != nil {
		t.Fatal(err)
	}
	q, err := jobs.NewQueue(store, jobs.Policy{Timeout: 30 * time.Second, Restarts: 1, Window: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		q.Close()
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	snap := fixture(t)
	snap.facts[typeRecording] = append(snap.facts[typeRecording], fact{raw: json.RawMessage(`{}`), fields: fields{ID: soundID, At: "2026-01-02T10:00:00Z", Kind: kindSound, Path: "zoom.WAV", SHA256: digest}})
	h := newHolder()
	h.value.Store(&View{Snap: snap, Tools: Tools{FFmpeg: Tool{Path: path, Version: version}}})
	return &soundRig{root: root, ffmpeg: path, srv: &server{views: h, store: store, queue: q, cfg: config.Config{DataRoot: root, CacheDir: cache, JobTimeout: 30 * time.Second}, log: slog.New(slog.NewTextHandler(io.Discard, nil))}}
}

func (s *soundRig) get(url, span string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", url, nil)
	if span != "" {
		r.Header.Set("Range", span)
	}
	w := httptest.NewRecorder()
	s.srv.handler().ServeHTTP(w, r)
	return w
}

// decode reads a served mix back as the two channels a browser would play.
func (s *soundRig) decode(t *testing.T, mp4 []byte) (left, right []float64) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "mix.m4a")
	if err := os.WriteFile(path, mp4, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(s.ffmpeg, "-nostdin", "-v", "error", "-i", path, "-f", "f32le", "-")
	var out, problems bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &problems
	if err := cmd.Run(); err != nil {
		t.Fatalf("%v %s", err, problems.String())
	}
	b := out.Bytes()
	for i := 0; i+8 <= len(b); i += 8 {
		left = append(left, float64(math.Float32frombits(binary.LittleEndian.Uint32(b[i:]))))
		right = append(right, float64(math.Float32frombits(binary.LittleEndian.Uint32(b[i+4:]))))
	}
	return left, right
}

func rms(v []float64) float64 {
	var sum float64
	for _, x := range v {
		sum += x * x
	}
	return math.Sqrt(sum / float64(len(v)))
}

// listing is every file under root with its size and time.
func listing(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		out = append(out, fmt.Sprintf("%s %d %d", path, info.Size(), info.ModTime().UnixNano()))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// onTheLeft is a tone that starts one second in, from the mic's left: capsules
// FLU and BLD hear more of it than FRD and BRU, as cardioids on a tetrahedron.
func onTheLeft(mic string) audiotest.Spec {
	near, far := 0.5*(1+1/math.Sqrt(3)), 0.5*(1-1/math.Sqrt(3))
	return audiotest.Spec{Seconds: 3, Mic: mic, Gains: []float64{near, far, near, far}, Signal: func(t float64) float64 {
		if t < 1 {
			return 0
		}
		return 0.5 * math.Sin(2*math.Pi*440*t)
	}}
}

// The mix a browser is served: stereo, the source on the side it was on, and at
// the second it was at, which is what keeps it in step with the video.
func TestSoundMixKeepsSideAndTime(t *testing.T) {
	t.Parallel()
	for mic, leftIsLoud := range map[string]bool{"Upright": true, "Upside Down": false} {
		rig := newSoundRig(t, onTheLeft(mic).Bytes(), "")
		before := listing(t, rig.root)
		w := rig.get("/audio/eeeeeeeeeeee", "")
		if w.Code != 200 || w.Header().Get("Content-Type") != "audio/mp4" || w.Header().Get("ETag") == "" {
			t.Fatalf("%s: %d %s", mic, w.Code, w.Body.String())
		}
		left, right := rig.decode(t, w.Body.Bytes())
		if !leftIsLoud {
			left, right = right, left
		}
		// AAC pads the end to a whole block of 1024 samples.
		if extra := len(left) - 3*audiotest.Rate; extra < 0 || extra > 1024 {
			t.Errorf("%s: %d samples, want %d", mic, len(left), 3*audiotest.Rate)
		}
		if loud, quiet := rms(left[audiotest.Rate*3/2:audiotest.Rate*5/2]), rms(right[audiotest.Rate*3/2:audiotest.Rate*5/2]); loud < 0.3 || quiet > 0.02 {
			t.Errorf("%s: rms %f on its side and %f on the other", mic, loud, quiet)
		}
		onset := slices.IndexFunc(left, func(v float64) bool { return math.Abs(v) > 0.1 })
		if at := float64(onset) / audiotest.Rate; math.Abs(at-1) > 0.005 {
			t.Errorf("%s: the tone starts at %f s, want 1", mic, at)
		}
		// Made once: a range is answered from the cache, with the same bytes and
		// without the file it was made from.
		if after := listing(t, rig.root); !slices.Equal(before, after) {
			t.Errorf("%s: the data root changed\n%v\n%v", mic, before, after)
		}
		if err := os.Remove(filepath.Join(rig.root, "zoom.WAV")); err != nil {
			t.Fatal(err)
		}
		part := rig.get("/audio/eeeeeeeeeeee", "bytes=0-3")
		if part.Code != 206 || !bytes.Equal(part.Body.Bytes(), w.Body.Bytes()[:4]) {
			t.Fatalf("%s: range %d", mic, part.Code)
		}
	}
}

// A recorder that lost power leaves a data size of nothing. What is there is
// mixed.
func TestSoundMixReadsAnUnclosedRecording(t *testing.T) {
	t.Parallel()
	spec := onTheLeft("Upright")
	spec.DataSizeField = 0xFFFFFFFF
	rig := newSoundRig(t, spec.Bytes(), "")
	w := rig.get("/audio/eeeeeeeeeeee", "")
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if left, _ := rig.decode(t, w.Body.Bytes()); len(left) < 3*audiotest.Rate {
		t.Fatalf("%d samples", len(left))
	}
}

// A recording whose bytes are not its digest is not mixed, and a clip has no
// sound route nor a sound recording a video.
func TestSoundMixRefusals(t *testing.T) {
	t.Parallel()
	rig := newSoundRig(t, onTheLeft("Upright").Bytes(), strings.Repeat("a", 64))
	if w := rig.get("/audio/eeeeeeeeeeee", ""); w.Code != 500 || !strings.Contains(w.Body.String(), "digest") {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	for url, code := range map[string]int{"/audio/cccccccccccc": 404, "/audio/ffffffffffff": 404, "/audio/nothex": 400, "/video/eeeeeeeeeeee": 404} {
		if w := rig.get(url, ""); w.Code != code {
			t.Errorf("%s %d %s", url, w.Code, w.Body.String())
		}
	}
}
