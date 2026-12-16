package jobs

import (
	"os"
	"path/filepath"
)

// Scratch removes garbage left by an earlier job and makes an empty work
// directory on the cache disk. Call only while holding the heavy slot.
func Scratch(cacheDir string) (string, error) {
	tmp := filepath.Join(cacheDir, "tmp")
	if err := os.RemoveAll(tmp); err != nil { //nolint:gosec,nolintlint // Path is the fixed tmp directory under the configured cache root.
		return "", err
	}
	if err := os.MkdirAll(tmp, 0o700); err != nil { //nolint:gosec,nolintlint // Path is the fixed tmp directory under the configured cache root.
		return "", err
	}
	return os.MkdirTemp(tmp, "job-")
}
