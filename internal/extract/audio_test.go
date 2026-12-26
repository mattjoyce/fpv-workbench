//go:build darwin || linux

package extract

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	"github.com/mattjoyce/fpv-workbench/internal/session"
	"github.com/mattjoyce/fpv-workbench/internal/testutil/audiotest"
	"github.com/mattjoyce/fpv-workbench/internal/testutil/fakedecoder"
)

// audioSpec is a recording of a steady 900 Hz tone and a little noise.
func audioSpec(seconds float64) audiotest.Spec {
	return audiotest.Spec{Seconds: seconds, Noise: 1e-4, Seed: 5, Date: "2026-12-12", TimeRef: 964800000, Padding: 3000,
		Signal: func(t float64) float64 { return 0.05 * math.Sin(2*math.Pi*900*t) }}
}

// addAudio puts a recording in the world's audio folder and returns its path
// relative to the data root and its bytes' digest. declared says whether the
// folder's manifest lists it.
func addAudio(t *testing.T, w *world, name string, spec audiotest.Spec, declared bool) (rel, digest string) {
	t.Helper()
	return addAudioBytes(t, w, name, spec.Bytes(), declared)
}

func addAudioBytes(t *testing.T, w *world, name string, raw []byte, declared bool) (rel, digest string) {
	t.Helper()
	dir := filepath.Join(w.root, "flights", w.session, "evidence", "audio")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	digest = sum(string(raw))
	if declared {
		f, err := os.OpenFile(filepath.Join(dir, "SHA256SUMS"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		_, werr := fmt.Fprintf(f, "%s  %s\n", digest, name)
		if err := errors.Join(werr, f.Close()); err != nil {
			t.Fatal(err)
		}
	}
	return "flights/" + w.session + "/evidence/audio/" + name, digest
}

func audioExtractor(t *testing.T, w *world) (*extractor, *atomic.Int64, *atomic.Int64) {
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
	e := &extractor{cfg: w.cfg, store: store, queue: q, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	var opens, read atomic.Int64
	e.openSource = func(root, rel string) (io.ReadCloser, error) {
		f, err := openEvidence(root, rel)
		if err != nil {
			return nil, err
		}
		opens.Add(1)
		return countedSource{f, &read}, nil
	}
	return e, &opens, &read
}

func TestARecordingIsReadOnceAndACachedOneCostsNoRead(t *testing.T) {
	t.Parallel()
	w := newWorld(t, fakedecoder.Options{})
	rel, digest := addAudio(t, w, "261212_001.WAV", audioSpec(3), true)
	e, opens, read := audioExtractor(t, w)
	ev := session.Evidence{Path: rel, SHA256: digest}
	raw := audioSpec(3).Bytes()
	tgt := target{ev, KindAudio}
	res := e.one(t.Context(), tgt)
	if len(res) != 1 {
		t.Fatal(res)
	}
	first := res[0]
	if first.Job != AudioJob || first.Status != StatusOK || first.Cached || !first.Declared || first.SHA256 != digest || first.Entry == "" {
		t.Fatalf("%+v", first)
	}
	if opens.Load() != 1 || read.Load() != int64(len(raw)) {
		t.Fatalf("the file was opened %d times and %d of %d bytes were read", opens.Load(), read.Load(), len(raw))
	}
	a := first.Audio
	if a == nil || a.DurationS != 3 || a.SampleRate != 48000 || a.Channels != 4 || a.Bits != 24 || a.Frames != 114 || a.Bins != 683 || a.HeaderStart != "2026-12-12T05:35:00.000" || a.MicPosition != "Upright" {
		t.Fatalf("%+v", a)
	}
	// A second run is a hit that costs no read of the share.
	res = e.one(t.Context(), tgt)
	if !res[0].Cached || res[0].Status != StatusOK || opens.Load() != 1 || read.Load() != int64(len(raw)) {
		t.Fatalf("%+v opens %d read %d", res[0], opens.Load(), read.Load())
	}
	// Whoever reads it back gets the spectrum.
	tr := &Traces{cfg: w.cfg, store: e.store}
	f, err := tr.ReadSpectrum(t.Context(), ev)
	if err != nil || f.Frames != 114 || len(f.Data) != 114*683 || f.Recording.TimeReference != 964800000 {
		t.Fatalf("%v %v", f.Header, err)
	}
	if _, err := tr.Read(t.Context(), ev); err == nil {
		t.Fatal("a recording is not read as traces")
	}
}

func TestARecordingThatIsNotTheOneNamedIsRefusedAndNothingIsStored(t *testing.T) {
	t.Parallel()
	w := newWorld(t, fakedecoder.Options{})
	rel, digest := addAudio(t, w, "261212_001.WAV", audioSpec(2), true)
	// Someone changed the file after the manifest was written.
	if err := os.WriteFile(filepath.Join(w.root, filepath.FromSlash(rel)), audioSpec(2.5).Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	e, _, _ := audioExtractor(t, w)
	for range 2 {
		res := e.one(t.Context(), target{session.Evidence{Path: rel, SHA256: digest}, KindAudio})[0]
		if res.Status != StatusFailed || res.RetryMayHelp || res.Cached || res.Entry != "" || !strings.Contains(res.Reason, "evidence is never fixed") {
			t.Fatalf("%+v", res)
		}
	}
	if n, err := jobsSummary(t, w); err != nil || n != 0 {
		t.Fatalf("%d cache entries for a refused file, %v", n, err)
	}
}

func TestARecordingWithNoDigestIsReadToLearnItsKeyAndExtractedOnce(t *testing.T) {
	t.Parallel()
	w := newWorld(t, fakedecoder.Options{})
	rel, digest := addAudio(t, w, "261206_001.WAV", audioSpec(2), false)
	e, opens, read := audioExtractor(t, w)
	tgt := target{session.Evidence{Path: rel}, KindAudio}
	size := int64(len(audioSpec(2).Bytes()))
	res := e.one(t.Context(), tgt)[0]
	if res.Status != StatusOK || res.Declared || res.SHA256 != digest || res.Cached || opens.Load() != 2 || read.Load() != 2*size {
		t.Fatalf("%+v opens %d read %d", res, opens.Load(), read.Load())
	}
	// With no digest to name the key, every run reads the file once to learn it.
	res = e.one(t.Context(), tgt)[0]
	if !res.Cached || res.Status != StatusOK || opens.Load() != 3 || read.Load() != 3*size {
		t.Fatalf("%+v opens %d read %d", res, opens.Load(), read.Load())
	}
}

func TestAFileThatIsNotAnAFormatRecordingFailsOnItsOwnAndIsRemembered(t *testing.T) {
	t.Parallel()
	w := newWorld(t, fakedecoder.Options{})
	spec := audioSpec(1)
	spec.Tracks = []string{"L", "R"}
	rel, digest := addAudio(t, w, "stereo.WAV", spec, true)
	junkRel, junkDigest := addAudioBytes(t, w, "junk.WAV", []byte("this is not a recording, only text, and a little longer than a header"), true)
	e, _, read := audioExtractor(t, w)
	res := e.one(t.Context(), target{session.Evidence{Path: rel, SHA256: digest}, KindAudio})[0]
	if res.Status != StatusFailed || res.RetryMayHelp || !strings.Contains(res.Reason, "not an A-format recording") {
		t.Fatalf("%+v", res)
	}
	junk := e.one(t.Context(), target{session.Evidence{Path: junkRel, SHA256: junkDigest}, KindAudio})[0]
	if junk.Status != StatusFailed || junk.RetryMayHelp || !strings.Contains(junk.Reason, "not a WAV") {
		t.Fatalf("%+v", junk)
	}
	// The failure is a result under the key, and the file is not read again.
	before := read.Load()
	again := e.one(t.Context(), target{session.Evidence{Path: rel, SHA256: digest}, KindAudio})[0]
	if !again.Cached || again.Status != StatusFailed || again.Reason != res.Reason || read.Load() != before {
		t.Fatalf("%+v", again)
	}
}

func TestExtractRunTakesRecordingsAndOptionsLeaveThemOut(t *testing.T) {
	t.Parallel()
	w := newWorld(t, fakedecoder.Options{})
	addAudio(t, w, "261212_001.WAV", audioSpec(1.5), true)
	r := w.run(Options{})
	a := find(t, r, "261212_001.WAV")
	if r.ExitCode() != 0 || a.Job != AudioJob || a.Status != StatusOK || a.Audio == nil || r.Summary.OK != 4 {
		t.Fatalf("exit %d %+v %+v", r.ExitCode(), a, r.Summary)
	}
	for _, res := range r.Results {
		if strings.HasSuffix(res.File, "SHA256SUMS") {
			t.Errorf("extract took %s", res.File)
		}
	}
	without := w.run(Options{WithoutAudio: true})
	for _, res := range without.Results {
		if res.Job == AudioJob {
			t.Fatalf("%+v", res)
		}
	}
	if wav := w.run(Options{}); !find(t, wav, "261212_001.WAV").Cached {
		t.Fatal("not cached")
	}
	// A .wav outside an audio folder is not a recording extract reads.
	write(t, filepath.Join(w.root, "flights", w.session, "evidence", "video", "x.wav"), "x")
	for _, res := range w.run(Options{}).Results {
		if strings.HasSuffix(res.File, "x.wav") {
			t.Fatal("a wav outside audio was read")
		}
	}
}

func TestACancelledRecordingJobStoresNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t, fakedecoder.Options{})
	rel, digest := addAudio(t, w, "261212_001.WAV", audioSpec(3), true)
	e, _, _ := audioExtractor(t, w)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	res := e.one(ctx, target{session.Evidence{Path: rel, SHA256: digest}, KindAudio})[0]
	if res.Status != StatusSkipped || !res.RetryMayHelp {
		t.Fatalf("%+v", res)
	}
	if n, err := jobsSummary(t, w); err != nil || n != 0 {
		t.Fatalf("%d cache entries after a cancel, %v", n, err)
	}
}

// The decode job's version changed so that every blackbox cache is rebuilt with
// motor_poles in its info, and the audio job's key names no tool.
func TestTheDecodeVersionKeepsMotorPolesAndAnAudioKeyNamesNoTool(t *testing.T) {
	t.Parallel()
	if got := KeyFor(DecodeJob, strings.Repeat("a", 64), "tool 1").Version; !strings.HasPrefix(got, "6-m") {
		t.Fatalf("decode version %q", got)
	}
	k := AudioKey(strings.Repeat("b", 64))
	if k.Job != AudioJob || k.Version != audioVersion || len(k.Tools) != 0 {
		t.Fatalf("%+v", k)
	}
	if KeyFor(AudioJob, strings.Repeat("b", 64), "ignored").Job != AudioJob {
		t.Fatal("KeyFor does not know the audio job")
	}
	if _, err := k.Path(); err != nil {
		t.Fatal(err)
	}
}

// flakyOnce fails one read part way, as a share does, and then reads on from the
// same place, so the bytes that were hashed are all of the file's.
type flakyOnce struct {
	io.ReadCloser
	after  int
	read   int
	failed bool
}

func (f *flakyOnce) Read(p []byte) (int, error) {
	if !f.failed && f.read >= f.after {
		f.failed = true
		return 0, errors.New("the share dropped the read")
	}
	n, err := f.ReadCloser.Read(p[:min(len(p), 100_000)])
	f.read += n
	return n, err
}

// A read the share failed in the middle of the transform stays the share's, and
// is retried, even though the digest of what was read afterwards is the right one.
func TestAReadErrorMidTransformIsTransientEvenIfTheDigestLaterMatches(t *testing.T) {
	t.Parallel()
	w := newWorld(t, fakedecoder.Options{})
	rel, digest := addAudio(t, w, "261212_001.WAV", audioSpec(3), true)
	e, _, _ := audioExtractor(t, w)
	flaky := true
	e.openSource = func(root, rel string) (io.ReadCloser, error) {
		f, err := openEvidence(root, rel)
		if err != nil || !flaky {
			return f, err
		}
		return &flakyOnce{ReadCloser: f, after: 200_000}, nil
	}
	tgt := target{session.Evidence{Path: rel, SHA256: digest}, KindAudio}
	res := e.one(t.Context(), tgt)[0]
	if res.Status != StatusFailed || !res.RetryMayHelp || !strings.Contains(res.Reason, "dropped") {
		t.Fatalf("%+v", res)
	}
	flaky = false
	if res = e.one(t.Context(), tgt)[0]; res.Status != StatusOK || res.Cached {
		t.Fatalf("the retry %+v", res)
	}
}
