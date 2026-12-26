//go:build darwin || linux

package extract

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/picture"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
	"github.com/mattjoyce/fpv-workbench/internal/video"
)

func clipTools(t *testing.T) video.Tools {
	t.Helper()
	var tools video.Tools
	for name, into := range map[string]*string{"ffmpeg": &tools.FFmpeg, "ffprobe": &tools.FFprobe} {
		p, err := exec.LookPath(name)
		if err != nil {
			t.Skipf("%s is not installed", name)
		}
		*into = p
	}
	return tools
}

func makeSource(t *testing.T, ffmpeg, name, source string, encode ...string) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), name)
	args := append([]string{"-v", "error", "-nostdin", "-y", "-f", "lavfi", "-i", source}, encode...)
	if b, err := exec.Command(ffmpeg, append(args, "-pix_fmt", "yuv420p", out)...).CombinedOutput(); err != nil { //nolint:gosec,nolintlint // The test's own ffmpeg.
		t.Fatalf("making the clip: %v: %s", err, b)
	}
	return out
}

// onePassLog is the pass as it was before rung 6.2b, one frame at a time with
// its own copies of the previous planes. It is what pictureLog must still give.
func onePassLog(t *testing.T, tools video.Tools, name string) traces.Log {
	t.Helper()
	var l traces.Log
	var y, cb, cr []byte
	info, frames, err := video.StreamYUV(t.Context(), tools, name, func(info video.Info, b []byte) {
		if y == nil {
			l = picture.NewLog(info.Width, info.Height, info.FPSNum, info.FPSDen)
		}
		ysize, csize := info.Width*info.Height, ((info.Width+1)/2)*((info.Height+1)/2)
		f := picture.Frame{Width: info.Width, Height: info.Height, Y: b[:ysize], Cb: b[ysize : ysize+csize], Cr: b[ysize+csize:]}
		s, err := picture.Measure(f, y)
		if err != nil {
			t.Error(err)
			return
		}
		if s.ChromaBurst, err = picture.ChromaBurst(f, y, cb, cr); err != nil {
			t.Error(err)
			return
		}
		picture.Append(&l, int64(l.Rows)*1_000_000*int64(info.FPSDen)/int64(info.FPSNum), s)
		y, cb, cr = append(y[:0], f.Y...), append(cb[:0], f.Cb...), append(cr[:0], f.Cr...)
	})
	if err != nil {
		t.Fatal(err)
	}
	l.DurationUs = int64(frames) * 1_000_000 * int64(info.FPSDen) / int64(info.FPSNum)
	return l
}

func traceBytes(t *testing.T, l traces.Log) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := traces.Write(&b, traces.File{Kind: traces.KindPicture, Logs: []traces.Log{l}}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestPictureLogBytesMatchTheOneFrameAtATimePass(t *testing.T) {
	t.Parallel()
	tools := clipTools(t)
	for _, c := range []struct {
		name, source string
		encode       []string
		rows         int
	}{
		// Odd dimensions, and noise that differs in every frame and plane.
		{"odd.mkv", "testsrc2=s=161x121:r=30:d=3,noise=alls=30:allf=t", []string{"-c:v", "ffv1"}, 90},
		// Taller than the fixed measuring bands, grey, with a fractional rate.
		{"tall.mkv", "testsrc2=s=64x400:r=30000/1001:d=2,format=gray,noise=alls=60:allf=t", []string{"-c:v", "ffv1"}, 60},
		{"moving.mov", "testsrc2=s=320x240:r=25:d=2", []string{"-c:v", "mpeg4", "-q:v", "3"}, 50},
		// Fewer frames than the pass holds.
		{"short.mkv", "testsrc2=s=48x64:r=10:d=0.3", []string{"-c:v", "ffv1"}, 3},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			clip := makeSource(t, tools.FFmpeg, c.name, c.source, c.encode...)
			got, err := pictureLog(t.Context(), tools, clip)
			if err != nil {
				t.Fatal(err)
			}
			want := onePassLog(t, tools, clip)
			want.Notes = got.Notes // whether the container counts its frames
			if got.Rows != c.rows {
				t.Fatalf("%d rows", got.Rows)
			}
			if !bytes.Equal(traceBytes(t, got), traceBytes(t, want)) {
				t.Fatal("the trace differs from the one-frame-at-a-time pass")
			}
		})
	}
}

// wrapped is a program that runs script with the real ffmpeg as "$FFMPEG".
func wrapped(t *testing.T, tools video.Tools, script string) video.Tools {
	t.Helper()
	p := filepath.Join(t.TempDir(), "ffmpeg")
	body := fmt.Sprintf("#!/bin/sh\nFFMPEG=%q\n%s\n", tools.FFmpeg, script)
	if err := os.WriteFile(p, []byte(body), 0o700); err != nil { //nolint:gosec,nolintlint // The test's own script.
		t.Fatal(err)
	}
	tools.FFmpeg = p
	return tools
}

// 40 frames of 64x80, each 7680 bytes, far more than the pass holds.
func failureClip(t *testing.T, tools video.Tools) string {
	t.Helper()
	return makeSource(t, tools.FFmpeg, "clip.mkv", "testsrc2=s=64x80:r=20:d=2", "-c:v", "ffv1")
}

func TestPictureLogReturnsAFailureAfterFramesWereMeasured(t *testing.T) {
	t.Parallel()
	tools := clipTools(t)
	clip := failureClip(t, tools)
	for name, c := range map[string]struct{ script, want string }{
		"ffmpeg fails":     {`"$FFMPEG" "$@"; echo broke >&2; exit 1`, "ffmpeg failed"},
		"cut mid frame":    {`"$FFMPEG" "$@" | head -c 161000`, "reading the frames"},
		"too few pictures": {`"$FFMPEG" "$@" | head -c 153600`, "20 pictures"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := wrapped(t, tools, c.script)
			// A container that counts its frames is needed for the last case.
			use := clip
			if name == "too few pictures" {
				use = makeSource(t, tools.FFmpeg, "counted.mov", "testsrc2=s=64x80:r=20:d=2", "-c:v", "mpeg4")
			}
			l, err := pictureLog(t.Context(), w, use)
			if err == nil || !strings.Contains(err.Error(), c.want) || l.Rows != 0 {
				t.Fatalf("%d rows, %v", l.Rows, err)
			}
		})
	}
}

func TestPictureLogStopsWhenItsContextEnds(t *testing.T) {
	t.Parallel()
	tools := clipTools(t)
	clip := failureClip(t, tools)
	// Every frame is decoded and then the tool hangs, so the cancel arrives
	// while the pass still has measures to collect.
	marker := filepath.Join(t.TempDir(), "decoded")
	w := wrapped(t, tools, fmt.Sprintf("\"$FFMPEG\" \"$@\"\ntouch %q\nexec sleep 300", marker))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	go func() {
		for ctx.Err() == nil {
			if _, err := os.Stat(marker); err == nil {
				cancel()
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	l, err := pictureLog(ctx, w, clip)
	if !errors.Is(err, context.Canceled) || l.Rows != 0 {
		t.Fatalf("%d rows, %v", l.Rows, err)
	}
}
