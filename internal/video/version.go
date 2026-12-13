package video

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/jobs"
)

// EstimatorVersion changes when a series the estimator makes could change: the
// analysis size, the patches, the way a shift is read, or the columns of a
// series. It is part of the cache key of the series.
const EstimatorVersion = "2"

// Version names an ffmpeg for the cache key: the version it reports and a digest
// of the binary, which tells two builds apart that report the same version. It
// returns the resolved path and the version.
func Version(ctx context.Context, tool string) (path, version string, err error) {
	path, err = exec.LookPath(tool)
	if err != nil {
		return "", "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var out capped
	out.max = 4096
	cmd := exec.Command(path, "-version") //nolint:gosec,nolintlint // The machine config names ffmpeg.
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := jobs.RunTool(ctx, cmd); err != nil {
		return "", "", fmt.Errorf("%s did not run: %w", path, err)
	}
	first, _, _ := strings.Cut(out.String(), "\n")
	fields := strings.Fields(first)
	if len(fields) < 3 || fields[0] != "ffmpeg" || fields[1] != "version" {
		return "", "", fmt.Errorf("%s is not ffmpeg (its version line is %q)", path, truncate(first, 60))
	}
	f, err := os.Open(path) //nolint:gosec,nolintlint // The machine config names ffmpeg.
	if err != nil {
		return "", "", err
	}
	h := sha256.New()
	_, err = io.Copy(h, f)
	if err = errors.Join(err, f.Close()); err != nil {
		return "", "", err
	}
	return path, fmt.Sprintf("%s, sha256:%x", fields[2], h.Sum(nil)[:6]), nil
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
