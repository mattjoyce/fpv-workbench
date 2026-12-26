package clip

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	"github.com/mattjoyce/fpv-workbench/internal/resolver"
)

// The remux job's name and version are part of the cache path, so a change to
// either leaves every entry already made unread. Change the version only when
// the output could change.
const (
	RemuxJob     = "clip-remux"
	RemuxVersion = "1"
)

// RemuxKey is the cache key of a clip's remuxed copy. The explorer and the
// remux command both name the entry with it. The ffmpeg version is the one
// video.Version reports.
func RemuxKey(sha256, ffmpegVersion string) (resolver.Key, error) {
	k := resolver.Key{Source: sha256, Job: RemuxJob, Version: RemuxVersion, Tools: map[string]string{"ffmpeg": ffmpegVersion}}
	_, err := k.Path()
	return k, err
}

// Remux is the job that copies a clip's video, re-encodes its first audio
// stream to AAC and moves the index to the front, so a browser plays and seeks
// it. ffmpeg is the path and version video.Version resolved.
func Remux(ffmpeg, ffmpegVersion string) Job {
	return Job{
		Key: func(c Clip) (resolver.Key, error) { return RemuxKey(c.SHA256, ffmpegVersion) },
		Run: func(ctx context.Context, in Staged, out *os.File) error { return remux(ctx, ffmpeg, in, out) },
	}
}

func remux(ctx context.Context, ffmpeg string, in Staged, out *os.File) error {
	return runFFmpeg(ctx, ffmpeg, "remux", in, out, "out.mp4",
		"-map", "0:v:0", "-map", "0:a:0?", "-c:v", "copy", "-c:a", "aac", "-b:a", "96k", "-movflags", "+faststart", "-f", "mp4")
}

// runFFmpeg turns the staged copy into out. ffmpeg writes a file called name in
// the scratch directory, since an MP4 is finished by seeking back in it, and the
// file is then copied to out. what names the job in a failure.
func runFFmpeg(ctx context.Context, ffmpeg, what string, in Staged, out *os.File, name string, options ...string) error {
	output := filepath.Join(in.Work, name)
	args := append([]string{"-nostdin", "-v", "error", "-y", "-i", in.Input}, options...)
	cmd := exec.Command(ffmpeg, append(args, output)...) //nolint:gosec,nolintlint // Configured ffmpeg, fixed options and cache scratch paths; input is the digest-verified copy.
	var stderr limitedError
	cmd.Stderr = &stderr
	if err := jobs.RunTool(ctx, cmd); err != nil {
		return fmt.Errorf("%s failed (%s): %w", what, stderr.String(), err)
	}
	made, err := os.Open(output) //nolint:gosec,nolintlint // Output is a fixed name in the cache scratch directory.
	if err != nil {
		return jobs.Transient(err)
	}
	_, err = io.Copy(out, made)
	return jobs.Transient(errors.Join(err, made.Close()))
}

type limitedError struct{ b []byte }

func (b *limitedError) Write(p []byte) (int, error) {
	n := len(p)
	if len(b.b) < 4096 {
		b.b = append(b.b, p[:min(len(p), 4096-len(b.b))]...)
	}
	return n, nil
}
func (b *limitedError) String() string { return string(b.b) }
