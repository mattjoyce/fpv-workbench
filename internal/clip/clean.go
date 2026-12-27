package clip

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/clean"
	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	"github.com/mattjoyce/fpv-workbench/internal/resolver"
	"github.com/mattjoyce/fpv-workbench/internal/video"
)

// The cleaner job's name and version are part of the cache path. Bump
// CleanVersion only when cleaned output bytes could change.
const (
	CleanJob     = "clip-clean"
	CleanVersion = "1"
)

// GyroRef identifies one aligned blackbox log span included in a clip clean.
type GyroRef struct {
	SHA256   string `json:"sha256"`
	LogIndex int    `json:"log_index"`
	OffsetMs int64  `json:"offset_ms"`
}

// GyroDigest returns a deterministic cache-key digest for the aligned gyro
// spans contributing to a clip, or "none" when no gyro spans apply.
func GyroDigest(refs []GyroRef) string {
	if len(refs) == 0 {
		return "none"
	}
	sorted := slices.Clone(refs)
	slices.SortFunc(sorted, func(a, b GyroRef) int {
		if c := cmp.Compare(a.SHA256, b.SHA256); c != 0 {
			return c
		}
		if c := cmp.Compare(a.LogIndex, b.LogIndex); c != 0 {
			return c
		}
		return cmp.Compare(a.OffsetMs, b.OffsetMs)
	})
	b, _ := json.Marshal(sorted)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// CleanKey names the cache entry for a cleaned clip. Profile ID and settings
// digest are stored in Tools so serve can list cached versions directly from
// manifests without a database.
func CleanKey(sha256, ffmpegVersion, encoder, profileID, settingsDigest, gyroDigest string) (resolver.Key, error) {
	if gyroDigest == "" {
		gyroDigest = "none"
	}
	k := resolver.Key{
		Source:  sha256,
		Job:     CleanJob,
		Version: CleanVersion,
		Tools: map[string]string{
			"ffmpeg":   ffmpegVersion,
			"encoder":  encoder,
			"profile":  profileID,
			"settings": settingsDigest,
			"gyro":     gyroDigest,
		},
	}
	_, err := k.Path()
	return k, err
}

// CleanSpec configures the cached clip-clean job.
type CleanSpec struct {
	Tools         video.Tools
	FFmpegVersion string
	Profile       clean.Profile
	Encoder       string
	Workers       int
	Timeout       time.Duration
	// GyroFor returns the aligned gyro spans and their GyroDigest for c.
	// Nil means clean without gyro motion compensation ("none").
	GyroFor func(Clip) ([]clean.GyroSpan, string, error)
	// OnReport, if non-nil, receives the cleaner report after each clip succeeds.
	OnReport func(Clip, clean.Report)
}

// Clean builds a cached clip Job that cleans and grades each clip with spec.Profile.
func Clean(spec CleanSpec) (Job, error) {
	cfg, err := spec.Profile.ToConfig(spec.Encoder, spec.Workers, spec.Timeout)
	if err != nil {
		return Job{}, err
	}
	settingsDigest := spec.Profile.SettingsDigest()
	gyroFor := spec.GyroFor
	if gyroFor == nil {
		gyroFor = func(Clip) ([]clean.GyroSpan, string, error) { return nil, "none", nil }
	}
	return Job{
		Key: func(c Clip) (resolver.Key, error) {
			_, gyroDigest, err := gyroFor(c)
			if err != nil {
				return resolver.Key{}, err
			}
			return CleanKey(c.SHA256, spec.FFmpegVersion, cfg.Encoder, spec.Profile.ID, settingsDigest, gyroDigest)
		},
		Run: func(ctx context.Context, in Staged, out *os.File) error {
			spans, _, err := gyroFor(in.Clip)
			if err != nil {
				return fmt.Errorf("load gyro for %s: %w", in.Clip.ID, err)
			}
			output := filepath.Join(in.Work, "out.mp4")
			rep, err := clean.File(ctx, spec.Tools, in.Input, output, spans, cfg)
			if err != nil {
				return err
			}
			made, err := os.Open(output) //nolint:gosec,nolintlint // Output is the fixed out.mp4 name in the cache scratch directory.
			if err != nil {
				return jobs.Transient(err)
			}
			_, err = io.Copy(out, made)
			if err := errors.Join(err, made.Close()); err != nil {
				return jobs.Transient(err)
			}
			if spec.OnReport != nil {
				spec.OnReport(in.Clip, rep)
			}
			return nil
		},
	}, nil
}
