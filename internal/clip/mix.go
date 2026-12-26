package clip

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	"github.com/mattjoyce/fpv-workbench/internal/resolver"
	"github.com/mattjoyce/fpv-workbench/internal/wav"
)

// The mix job's name and version are part of the cache path, as the remux job's
// are. Change the version only when the output could change.
const (
	MixJob     = "audio-mix"
	MixVersion = "1"
)

// MixKey is the cache key of a sound recording's stereo mix. The ffmpeg version
// is the one video.Version reports.
func MixKey(sha256, ffmpegVersion string) (resolver.Key, error) {
	k := resolver.Key{Source: sha256, Job: MixJob, Version: MixVersion, Tools: map[string]string{"ffmpeg": ffmpegVersion}}
	_, err := k.Path()
	return k, err
}

// Mix is the job that makes the stereo AAC copy of a Zoom H3-VR A-format
// recording that a browser plays and seeks. Its first sample stays the
// recording's first sample, so the recording's time on the radio clock is the
// mix's too. ffmpeg is the path and version video.Version resolved.
func Mix(ffmpeg, ffmpegVersion string) Job {
	return Job{
		Key: func(c Clip) (resolver.Key, error) { return MixKey(c.SHA256, ffmpegVersion) },
		Run: func(ctx context.Context, in Staged, out *os.File) error { return mix(ctx, ffmpeg, in, out) },
	}
}

func mix(ctx context.Context, ffmpeg string, in Staged, out *os.File) error {
	info, err := wavHeader(in.Input)
	if err != nil {
		return err
	}
	// The mix takes the capsules by their place in the file, so the file must
	// say they are the capsules, in this order.
	if !info.IsAFormat() {
		return errors.New("not an A-format recording with the tracks FLU, FRD, BLD and BRU")
	}
	return runFFmpeg(ctx, ffmpeg, "mix", in, out, "out.m4a",
		"-map", "0:a:0", "-af", stereoPan(info.MicPosition), "-c:a", "aac", "-b:a", "160k", "-movflags", "+faststart", "-f", "mp4")
}

func wavHeader(path string) (info wav.Info, err error) {
	f, err := os.Open(path) //nolint:gosec,nolintlint // The digest-verified copy in the cache scratch directory.
	if err != nil {
		return info, jobs.Transient(err)
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	st, err := f.Stat()
	if err != nil {
		return info, jobs.Transient(err)
	}
	return wav.ReadHeader(io.Reader(f), st.Size())
}

// stereoPan is ffmpeg's pan filter from the four capsules to two virtual
// cardioids that face left and right. With cardioid capsules on a tetrahedron
// W = FLU+FRD+BLD+BRU and Y (left) = FLU-FRD+BLD-BRU, and the cardioid facing
// left is (W + sqrt(3) Y) / 4: (1+sqrt(3))/4 of each left capsule and
// (1-sqrt(3))/4 of each right one. A mic held upside down has its left on the
// pilot's right, so the two are exchanged. Tipping it forward (endfire) leaves
// left and right where they were.
func stereoPan(micPosition string) string {
	const (
		left  = "0.683013*c0-0.183013*c1+0.683013*c2-0.183013*c3"
		right = "-0.183013*c0+0.683013*c1-0.183013*c2+0.683013*c3"
	)
	a, b := left, right
	if p := strings.ToLower(micPosition); strings.Contains(p, "upside") || strings.Contains(p, "invert") {
		a, b = b, a
	}
	return fmt.Sprintf("pan=stereo|c0=%s|c1=%s", a, b)
}
