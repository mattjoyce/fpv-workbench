package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/anam"
	"github.com/mattjoyce/fpv-workbench/internal/clip"
	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/session"
)

// fakeAnam is the service boundary: the one thing the remux tests do not run for real.
type fakeAnam struct {
	facts []session.Fact
	err   error
	asked string
}

func (f *fakeAnam) ReadSnapshot(_ context.Context, id string) (session.Snapshot, error) {
	f.asked = id
	if f.err != nil {
		return session.Snapshot{}, f.err
	}
	return session.NewSnapshot(id, 9, f.facts), nil
}

func recording(id, path, digest string) session.Fact {
	return session.Fact{Type: "media.recording", Payload: fmt.Sprintf(`{"id":%q,"path":%q,"sha256":%q}`, id, path, digest)}
}

type remuxRig struct {
	cfg, data, cache string
	anam             *fakeAnam
	clips            []string
}

// newRemuxRig makes a data root with two real tiny clips and a config that names
// the real ffmpeg.
func newRemuxRig(t *testing.T) *remuxRig {
	t.Helper()
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg unavailable")
	}
	dir := t.TempDir()
	r := &remuxRig{data: filepath.Join(dir, "data"), cache: filepath.Join(dir, "cache"), cfg: filepath.Join(dir, "config.yaml"), anam: &fakeAnam{}}
	video := filepath.Join(r.data, "flights", "2026-01-02-site", "evidence", "video")
	if err := os.MkdirAll(video, 0o755); err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{"rec:aaaaaaaaaaaa", "rec:bbbbbbbbbbbb"} {
		name := fmt.Sprintf("clip%d.mov", i)
		file := filepath.Join(video, name)
		// The synthetic clips are the only media files this test processes.
		cmd := exec.Command(ffmpeg, "-nostdin", "-v", "error", "-y", "-f", "lavfi", "-i", fmt.Sprintf("color=c=black:s=%dx%d:r=10:d=0.3", 32+16*i, 32+16*i), "-f", "lavfi", "-i", "anullsrc=r=8000:cl=mono", "-t", "0.3", "-c:v", "mpeg4", "-c:a", "pcm_s16le", file)
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("synthetic clip %s %v", b, err)
		}
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		r.anam.facts = append(r.anam.facts, session.Fact{Type: "activity.session", Payload: `{"id":"session:2026-01-02-site"}`}, recording(id, "flights/2026-01-02-site/evidence/video/"+name, fmt.Sprintf("%x", sha256.Sum256(b))))
		r.clips = append(r.clips, id)
	}
	body := "data_root: " + r.data + "\nanam_url: http://127.0.0.1:1\ncache_dir: " + r.cache + "\nlisten_address: 127.0.0.1:1\nffmpeg: " + ffmpeg + "\n"
	if err := os.WriteFile(r.cfg, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *remuxRig) run(args ...string) (stdout, stderr string, err error) {
	var out, errOut bytes.Buffer
	err = remuxWith(context.Background(), append(args, "--config", r.cfg), &out, &errOut, r.anam)
	return out.String(), errOut.String(), err
}

func TestRemuxMakesEachClipThenSkipsThemWithoutTheShare(t *testing.T) {
	t.Parallel()
	r := newRemuxRig(t)
	out, errOut, err := r.run("flights/2026-01-02-site")
	if err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "made") || !strings.Contains(lines[0], "rec:aaaaaaaaaaaa") || !strings.HasPrefix(lines[1], "made") || !strings.Contains(lines[1], "clip1.mov") {
		t.Fatalf("one line per clip, made:\n%s", out)
	}
	if r.anam.asked != "session:2026-01-02-site" {
		t.Fatalf("asked Anam for %q", r.anam.asked)
	}
	// Nothing is written beside the evidence: the data root is as it was.
	if entries, _ := os.ReadDir(filepath.Join(r.data, "flights", "2026-01-02-site")); len(entries) != 1 || entries[0].Name() != "evidence" {
		t.Fatalf("the session folder changed: %v", entries)
	}
	// With the share gone, a second run reads only the cache.
	if err := os.RemoveAll(r.data); err != nil {
		t.Fatal(err)
	}
	out, _, err = r.run("2026-01-02-site")
	if err != nil {
		t.Fatal(err)
	}
	lines = strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "cached") || !strings.HasPrefix(lines[1], "cached") {
		t.Fatalf("one line per clip, cached:\n%s", out)
	}
}

func TestRemuxOneClipByID(t *testing.T) {
	t.Parallel()
	r := newRemuxRig(t)
	for _, form := range []string{"rec:bbbbbbbbbbbb", "bbbbbbbbbbbb"} {
		out, errOut, err := r.run("2026-01-02-site", "--clip", form)
		if err != nil || strings.Count(out, "\n") != 1 || !strings.Contains(out, "rec:bbbbbbbbbbbb") {
			t.Fatalf("%s: %q %v\n%s", form, out, err, errOut)
		}
	}
	_, _, err := r.run("2026-01-02-site", "--clip", "rec:cccccccccccc")
	if code := exitCode(err); code != 2 || !strings.Contains(err.Error(), "not a video recording") {
		t.Fatalf("an unknown clip exited %d: %v", code, err)
	}
	if _, _, err := r.run("2026-01-02-site", "--clip", "banana"); exitCode(err) != 2 {
		t.Fatalf("a bad id: %v", err)
	}
}

func TestRemuxFailedClipIsReportedAndExitsOne(t *testing.T) {
	t.Parallel()
	r := newRemuxRig(t)
	// The fact claims bytes the file does not have.
	r.anam.facts = append(r.anam.facts, recording("rec:dddddddddddd", "flights/2026-01-02-site/evidence/video/clip0.mov", strings.Repeat("0", 64)))
	out, errOut, err := r.run("2026-01-02-site")
	if strings.Contains(errOut, "failed") {
		t.Fatalf("the failure is reported by the error, not also here: %q", errOut)
	}
	if code := exitCode(err); code != 1 {
		t.Fatalf("exit %d: %v\n%s", code, err, out)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "made") || !strings.HasPrefix(lines[1], "made") || !strings.HasPrefix(lines[2], "failed") || !strings.Contains(lines[2], "digest") || !strings.Contains(lines[2], "rec:dddddddddddd") {
		t.Fatalf("%s", out)
	}
}

func TestRemuxUsageAndDependencies(t *testing.T) {
	t.Parallel()
	var out, errOut bytes.Buffer
	for _, args := range [][]string{{"remux"}, {"remux", "a", "b"}, {"remux", "../x"}, {"remux", "a/b"}} {
		out.Reset()
		if err := run(args, &out, &errOut); exitCode(err) != 2 || out.Len() != 0 {
			t.Fatalf("%v: exit %d, stdout %q, %v", args, exitCode(err), out.String(), err)
		}
	}
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.yaml")
	data := filepath.Join(dir, "data")
	if err := os.MkdirAll(data, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "data_root: " + data + "\nanam_url: http://127.0.0.1:1\ncache_dir: " + filepath.Join(dir, "cache") + "\nlisten_address: 127.0.0.1:1\nffmpeg: absent-ffmpeg\n"
	if err := os.WriteFile(cfg, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	// Anam not answering is a dependency.
	down := &fakeAnam{err: fmt.Errorf("read: %w", anam.ErrNotAnswering)}
	if err := remuxWith(context.Background(), []string{"s", "--config", cfg}, &out, &errOut, down); exitCode(err) != 3 {
		t.Fatalf("Anam down: exit %d %v", exitCode(err), err)
	}
	// A session Anam does not hold is the caller's.
	err := remuxWith(context.Background(), []string{"s", "--config", cfg}, &out, &errOut, &fakeAnam{})
	if exitCode(err) != 2 || !strings.Contains(err.Error(), "holds no session") {
		t.Fatalf("no such session: exit %d %v", exitCode(err), err)
	}
	// No ffmpeg is a dependency, and nothing is made.
	held := &fakeAnam{facts: []session.Fact{recording("rec:aaaaaaaaaaaa", "a.mov", strings.Repeat("a", 64))}}
	err = remuxWith(context.Background(), []string{"s", "--config", cfg}, &out, &errOut, held)
	if exitCode(err) != 3 || !strings.Contains(err.Error(), "ffmpeg") {
		t.Fatalf("no ffmpeg: exit %d %v", exitCode(err), err)
	}
	if _, err := os.Stat(filepath.Join(dir, "cache", "tmp")); err == nil {
		t.Fatal("work was started without ffmpeg")
	}
}

func TestRecordingsReadsTheFactsOfASnapshot(t *testing.T) {
	t.Parallel()
	snap := session.NewSnapshot("session:x", 7, []session.Fact{
		{Type: "activity.session", Payload: `{"id":"session:x"}`},
		{Type: typeRecording, Payload: `{"id":"rec:aaaaaaaaaaaa","path":"flights/x/evidence/video/a.mov","sha256":"` + strings.Repeat("a", 64) + `"}`},
		{Type: typeRecording, Payload: `{"id":"rec:bbbbbbbbbbbb"}`},
		{Type: typeRecording, Payload: `[]`},
		{Type: typeRecording, Payload: `{"id":"rec:cccccccccccc","kind":"sound","path":"flights/x/evidence/audio/a.WAV"}`},
	})
	got := recordings(snap)
	if len(got) != 3 || got[0].ID != "rec:aaaaaaaaaaaa" || got[0].Path != "flights/x/evidence/video/a.mov" || got[0].SHA256 != strings.Repeat("a", 64) || got[1].Path != "" || got[2] != (clip.Clip{}) {
		t.Fatalf("%+v", got)
	}
}

func TestRemuxSessionWithNoRecordingsSaysSoAndExitsZero(t *testing.T) {
	t.Parallel()
	r := newRemuxRig(t)
	r.anam.facts = []session.Fact{{Type: "activity.session", Payload: `{"id":"session:2026-01-02-site"}`}}
	out, errOut, err := r.run("flights/2026-01-02-site")
	if err != nil || strings.TrimSpace(out) != "no clips in session 2026-01-02-site" {
		t.Fatalf("%q %q %v", out, errOut, err)
	}
	if _, err := os.Stat(filepath.Join(r.cache, "tmp")); err == nil {
		t.Fatal("work was started for a session with no clips")
	}
}

func TestRemuxNamesTheFFmpegItResolved(t *testing.T) {
	t.Parallel()
	r := newRemuxRig(t)
	_, errOut, err := r.run("2026-01-02-site", "--clip", "rec:aaaaaaaaaaaa")
	if err != nil || !strings.Contains(errOut, "remux: ffmpeg /") || !strings.Contains(errOut, ", sha256:") {
		t.Fatalf("%q %v", errOut, err)
	}
}

// A share that does not answer stops the run with exit 3 at the first clip it
// cannot reach, and the later clips are not tried.
func TestRemuxStopsWhenTheShareDoesNotAnswer(t *testing.T) {
	t.Parallel()
	r := newRemuxRig(t)
	hung := make(chan struct{})
	t.Cleanup(func() { close(hung) })
	var out, errOut bytes.Buffer
	tune := func(m *clip.Maker) {
		m.SourceWait = 50 * time.Millisecond
		m.Source = func(string, string) (string, error) { <-hung; return "", nil }
	}
	err := remuxTuned(context.Background(), []string{"2026-01-02-site", "--config", r.cfg}, &out, &errOut, r.anam, tune)
	if code := exitCode(err); code != 3 || !errors.Is(err, config.ErrNotAnswering) {
		t.Fatalf("exit %d: %v", code, err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 1 || !strings.HasPrefix(lines[0], "stopped") || strings.Contains(out.String(), "failed") {
		t.Fatalf("a stopped clip is not a failed one, and the next is not tried:\n%s", out.String())
	}
	// The error says it once. The command prints nothing of its own about it.
	if strings.Contains(errOut.String(), "failed") || strings.Contains(errOut.String(), "not answering") {
		t.Fatalf("reported twice: %q", errOut.String())
	}
}

func TestRemuxIsInTheUsage(t *testing.T) {
	t.Parallel()
	if !strings.Contains(usage, "  remux <session> [--clip rec:<id>]") {
		t.Fatal("usage does not list remux")
	}
}
