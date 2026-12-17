//go:build darwin || linux

package extract

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	"github.com/mattjoyce/fpv-workbench/internal/picture"
	"github.com/mattjoyce/fpv-workbench/internal/session"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
	"github.com/mattjoyce/fpv-workbench/internal/video"
)

type countedSource struct {
	io.ReadCloser
	bytes *atomic.Int64
}

func (c countedSource) Read(b []byte) (int, error) {
	n, err := c.ReadCloser.Read(b)
	c.bytes.Add(int64(n))
	return n, err
}

func pictureExtractor(t *testing.T, w *world) *extractor {
	t.Helper()
	store, err := jobs.Open(w.cfg.CacheDir)
	if err != nil {
		t.Fatal(err)
	}
	q, err := jobs.NewQueue(store, jobs.Policy{Timeout: time.Minute, Restarts: 1, Window: time.Minute})
	if err != nil {
		_ = store.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { q.Close(); _ = store.Close() })
	ffmpeg, version, err := video.Version(t.Context(), w.cfg.FFmpeg)
	if err != nil {
		t.Fatal(err)
	}
	return &extractor{cfg: w.cfg, store: store, queue: q, ffmpeg: ffmpeg, ffprobe: w.cfg.FFprobe, ffmpegVersion: version, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

func TestBothClipJobsShareOneReadAndCacheIndependently(t *testing.T) {
	t.Parallel()
	w := videoWorld(t)
	e := pictureExtractor(t, w)
	rel := "flights/" + w.session + "/evidence/video/VID00001.mov"
	input, err := os.ReadFile(filepath.Join(w.root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	var opens, read atomic.Int64
	e.openSource = func(root, rel string) (io.ReadCloser, error) {
		f, err := openEvidence(root, rel)
		if err != nil {
			return nil, err
		}
		opens.Add(1)
		return countedSource{f, &read}, nil
	}
	target := target{session.Evidence{Path: rel, SHA256: sum(string(input))}, traces.KindVideo}
	results := e.one(t.Context(), target)
	if len(results) != 2 || opens.Load() != 1 || read.Load() != int64(len(input)) {
		t.Fatalf("%+v opens=%d bytes=%d", results, opens.Load(), read.Load())
	}
	for _, r := range results {
		if r.Status != StatusOK || r.Cached {
			t.Fatal(r)
		}
	}
	key := TraceKey(traces.KindPicture, target.ev.SHA256, e.ffmpegVersion)
	first, err := e.store.ReadVerified(key)
	if err != nil {
		t.Fatal(err)
	}
	file, err := traces.Read(bytes.NewReader(first))
	if err != nil || file.Kind != traces.KindPicture || file.Logs[0].Rows != 50 {
		t.Fatalf("%+v %v", file, err)
	}
	diff, _ := file.Logs[0].Column("diff_prev")
	if diff.Data[0] != traces.Missing || diff.Data[1] == traces.Missing {
		t.Fatal(diff.Data[:2])
	}
	// The burst compares each frame's colour with the frame before. Extract
	// reuses one decode buffer, so only its own copies of the previous planes
	// keep a later burst from comparing a frame with itself and reading zero.
	burst, ok := file.Logs[0].Column("chroma_burst")
	if !ok || burst.Data[0] != traces.Missing {
		t.Fatalf("first burst %v %v", ok, burst.Data[:1])
	}
	moved := false
	for _, v := range burst.Data[1:] {
		if v == traces.Missing {
			t.Fatal("a burst after frame zero is missing")
		}
		moved = moved || v > 0
	}
	if !moved {
		t.Fatal("every burst after frame zero is zero on a moving colour clip")
	}
	// Keep motion cached but remove the picture entry. Only picture runs again.
	entry, err := key.Path()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(w.cfg.CacheDir, entry)); err != nil {
		t.Fatal(err)
	}
	results = e.one(t.Context(), target)
	if !results[0].Cached || results[1].Cached || results[1].Status != StatusOK || opens.Load() != 2 || read.Load() != int64(2*len(input)) {
		t.Fatal(results)
	}
	second, err := e.store.ReadVerified(key)
	if err != nil || !bytes.Equal(first, second) {
		t.Fatalf("different rerun bytes %v", err)
	}
	results = e.one(t.Context(), target)
	if !results[0].Cached || !results[1].Cached {
		t.Fatal(results)
	}
}

func TestPictureFailureIsCachedAndMotionKeyIsUnchanged(t *testing.T) {
	t.Parallel()
	w := videoWorld(t)
	e := pictureExtractor(t, w)
	rel := "flights/" + w.session + "/evidence/video/VID00002.mov"
	target := target{session.Evidence{Path: rel}, traces.KindVideo}
	first, second := e.one(t.Context(), target), e.one(t.Context(), target)
	if first[1].Job != PictureJob || first[1].Status != StatusFailed || first[1].RetryMayHelp || !second[1].Cached || second[1].Reason != first[1].Reason {
		t.Fatalf("%+v %+v", first, second)
	}
	digest := strings.Repeat("a", 64)
	k := TraceKey(traces.KindPicture, digest, "build, sha256:123456")
	if k.Job != PictureJob || k.Version != picture.Version || k.Source != digest || k.Tools["ffmpeg"] != "build, sha256:123456" {
		t.Fatal(k)
	}
	old := TraceKey(traces.KindVideo, digest, "build")
	if old.Job != MotionJob || old.Version != "3" || !reflect.DeepEqual(old.Tools, map[string]string{"ffmpeg": "build"}) {
		t.Fatal(old)
	}
	if TraceKey(traces.KindRadio, digest, "").Version != "3" {
		t.Fatal("radio key did not change")
	}
}

func TestSharedStageSurvivesOneJobReleasingIt(t *testing.T) {
	t.Parallel()
	root, dir := t.TempDir(), t.TempDir()
	write(t, filepath.Join(root, "clip"), "clip bytes")
	st, err := stageFile(root, dir, "clip")
	if err != nil {
		t.Fatal(err)
	}
	st.retain() // the job's reference
	if err := st.Close(); err != nil {
		t.Fatal(err)
	} // caller leaves
	b, err := io.ReadAll(st.reader())
	if err != nil || string(b) != "clip bytes" {
		t.Fatalf("%q %v", b, err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := st.f.Stat(); err == nil {
		t.Fatal("stage was not closed")
	}
}

// Cancellation exercises the same shared-stage ownership without changing
// process state.
func TestCancelledClipDoesNotConsumeStage(t *testing.T) {
	t.Parallel()
	w := videoWorld(t)
	e := pictureExtractor(t, w)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	out := e.one(ctx, target{session.Evidence{Path: "flights/" + w.session + "/evidence/video/VID00001.mov"}, traces.KindVideo})
	for _, r := range out {
		if r.Status != StatusSkipped {
			t.Fatal(r)
		}
	}
}

func TestPictureJobStoresVariableRateFailure(t *testing.T) {
	t.Parallel()
	w := videoWorld(t)
	e := pictureExtractor(t, w)
	rel := "flights/" + w.session + "/evidence/video/variable.mp4"
	cmd := exec.Command(e.ffmpeg, "-v", "error", "-nostdin", "-f", "lavfi", "-i", "testsrc2=s=24x80:r=10:d=1", "-vf", "select='not(eq(n,3))'", "-fps_mode", "vfr", "-c:v", "mpeg4", filepath.Join(w.root, filepath.FromSlash(rel)))
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, b)
	}
	target := target{session.Evidence{Path: rel}, traces.KindVideo}
	first, second := e.one(t.Context(), target), e.one(t.Context(), target)
	if first[1].Status != StatusFailed || first[1].RetryMayHelp || !strings.Contains(first[1].Reason, video.ErrVariableRate.Error()) || !second[1].Cached || second[1].Reason != first[1].Reason {
		t.Fatalf("%+v %+v", first, second)
	}
}
