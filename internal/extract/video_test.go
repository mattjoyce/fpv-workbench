//go:build darwin || linux

package extract

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/session"
	"github.com/mattjoyce/fpv-workbench/internal/testutil/fakedecoder"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
	"github.com/mattjoyce/fpv-workbench/internal/video"
)

// videoWorld is a session with a clip ffmpeg made (a textured picture that moves
// by itself), a file that is no clip with a clip's name, and the real ffmpeg.
func videoWorld(t *testing.T) *world {
	t.Helper()
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is not installed")
	}
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe is not installed")
	}
	w := newWorld(t, fakedecoder.Options{})
	vid := filepath.Join(w.root, "flights", w.session, "evidence", "video")
	cmd := exec.Command(ffmpeg, "-v", "error", "-nostdin", "-y", "-f", "lavfi", "-i", //nolint:gosec,nolintlint // The test's own ffmpeg.
		"testsrc2=s=320x240:r=25:d=2", "-c:v", "mpeg4", "-q:v", "3", "-pix_fmt", "yuv420p", filepath.Join(vid, "VID00001.mov"))
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("making the clip: %v: %s", err, b)
	}
	write(t, filepath.Join(vid, "VID00002.mov"), "this is not a movie")
	var sums strings.Builder
	for _, n := range []string{"VID00001.mov", "VID00002.mov"} {
		data, err := os.ReadFile(filepath.Join(vid, n)) //nolint:gosec,nolintlint // The test's own temp file.
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&sums, "%s  %s\n", sum(string(data)), n)
	}
	write(t, filepath.Join(vid, "SHA256SUMS"), sums.String())
	w.cfg.FFmpeg, w.cfg.FFprobe = ffmpeg, ffprobe
	return w
}

func TestAClipIsMeasuredCachedAndReadBack(t *testing.T) {
	t.Parallel()
	w := videoWorld(t)
	r := w.run(Options{})
	good, bad := find(t, r, "VID00001.mov"), find(t, r, "VID00002.mov")
	if good.Job != MotionJob || good.Status != StatusOK || good.Cached || len(good.Logs) != 1 || good.Logs[0].Frames != 49 || good.Logs[0].DurationS != 2 {
		t.Fatalf("%+v", good)
	}
	// A file that is no clip fails on its own, and the others are done.
	if bad.Job != MotionJob || bad.Status != StatusFailed || bad.RetryMayHelp || !strings.Contains(bad.Reason, "ffprobe") || r.ExitCode() != 1 {
		t.Fatalf("%+v exit %d", bad, r.ExitCode())
	}
	if r.Tools["ffmpeg"] == "" || !strings.Contains(r.Tools["ffmpeg"], "sha256:") {
		t.Errorf("tools %v", r.Tools)
	}
	// A second run is served from the cache, the failure too.
	again := w.run(Options{})
	if g, b := find(t, again, "VID00001.mov"), find(t, again, "VID00002.mov"); !g.Cached || g.Status != StatusOK || !b.Cached || b.Status != StatusFailed || b.Reason != bad.Reason {
		t.Fatalf("%+v %+v", g, b)
	}
	// Whoever reads the traces back gets the series.
	folder, _, err := ReadFolder(w.cfg.DataRoot, w.session, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	tr, err := OpenTraces(w.cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tr.Close() }()
	for _, ev := range folder.Evidence() {
		switch {
		case strings.HasSuffix(ev.Path, "VID00001.mov"):
			f, err := tr.Read(t.Context(), ev)
			if err != nil {
				t.Fatal(err)
			}
			s, err := video.FromFile(f)
			if err != nil || f.Kind != traces.KindVideo || s.Len() != 49 || s.Frames != 50 || s.FPS() != 25 {
				t.Fatalf("%v %+v", err, s.Info)
			}
		case strings.HasSuffix(ev.Path, "VID00002.mov"):
			var failed *FailedError
			if _, err := tr.Read(t.Context(), ev); !errors.As(err, &failed) || failed.RetryMayHelp {
				t.Fatalf("%v", err)
			}
		}
	}
}

func TestClipsCanBeLeftOutAndAMissingFFmpegSkipsThemAndExits3(t *testing.T) {
	t.Parallel()
	w := videoWorld(t)
	r := w.run(Options{WithoutVideo: true})
	for _, res := range r.Results {
		if res.Job == MotionJob {
			t.Errorf("a clip was read: %+v", res)
		}
	}
	w.cfg.FFmpeg = filepath.Join(t.TempDir(), "no-such-ffmpeg")
	r = w.run(Options{})
	if r.ExitCode() != 3 {
		t.Fatalf("exit %d, %+v", r.ExitCode(), r.Summary)
	}
	if s := find(t, r, "VID00001.mov"); s.Status != StatusSkipped || !s.RetryMayHelp || !strings.Contains(s.Reason, "ffmpeg is not available") {
		t.Fatalf("%+v", s)
	}
	// The logs of the session are done all the same.
	if b := find(t, r, "btfl_002.bbl"); b.Status != StatusOK {
		t.Fatalf("%+v", b)
	}
}

func TestOnlyVideoUnderAVideoFolderIsAClip(t *testing.T) {
	t.Parallel()
	for path, want := range map[string]bool{
		"flights/s/evidence/video/VID00001.mov":  true,
		"flights/s/evidence/Video/clip.MP4":      true,
		"flights/s/evidence/video/sub/a.mkv":     true,
		"flights/s/evidence/photos/IMG_0001.mov": false,
		"flights/s/evidence/video/notes.txt":     false,
		"flights/s/evidence/video/clip.avi":      false,
	} {
		kind, ok := Kind(session.Evidence{Path: path})
		if ok != want || (ok && kind != traces.KindVideo) {
			t.Errorf("%s: %q %v", path, kind, ok)
		}
	}
}

// hangingFFmpeg answers -version and, for anything else, starts a child, writes
// the child's pid to marker and waits, as an ffmpeg that stopped answering would.
func hangingFFmpeg(t *testing.T, marker string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "ffmpeg")
	script := fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = -version ]; then echo 'ffmpeg version 0.0-test'; exit 0; fi\nsleep 300 &\necho $! > %q\nwait\n", marker)
	if err := os.WriteFile(p, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAHungFFmpegIsKilledByTheJobTimeoutAndTheFailureMayBeRetried(t *testing.T) {
	t.Parallel()
	w := videoWorld(t)
	marker := filepath.Join(t.TempDir(), "pid")
	w.cfg.FFmpeg = hangingFFmpeg(t, marker)
	w.cfg.JobTimeout = 2 * time.Second
	start := time.Now()
	r := w.run(Options{})
	if time.Since(start) > 30*time.Second {
		t.Fatalf("took %s", time.Since(start))
	}
	res := find(t, r, "VID00001.mov")
	if res.Status != StatusFailed || !res.RetryMayHelp {
		t.Fatalf("%+v", res)
	}
	raw, err := os.ReadFile(marker) //nolint:gosec,nolintlint // The test's own temp file.
	if err != nil {
		t.Fatalf("the child never started: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for syscall.Kill(pid, 0) == nil && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if syscall.Kill(pid, 0) == nil {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Errorf("the child %d is still running", pid)
	}
}

func TestAnFFmpegKilledFromOutsideIsATransientFailureAndOneThatCrashesIsNot(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		signal string
		retry  bool
	}{{"KILL", true}, {"SEGV", false}} {
		w := videoWorld(t)
		p := filepath.Join(t.TempDir(), "ffmpeg")
		script := "#!/bin/sh\nif [ \"$1\" = -version ]; then echo 'ffmpeg version 0.0-test'; exit 0; fi\nkill -" + c.signal + " $$\n"
		if err := os.WriteFile(p, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		w.cfg.FFmpeg = p
		res := find(t, w.run(Options{}), "VID00001.mov")
		if res.Status != StatusFailed || res.RetryMayHelp != c.retry {
			t.Errorf("%s: %+v", c.signal, res)
		}
	}
}
