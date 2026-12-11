// Package resolver maps evidence facts and derived jobs to local paths.
package resolver

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// ValidEvidencePath reports whether a slash-separated fact path can name local evidence.
func ValidEvidencePath(name string) bool {
	return name != "." && fs.ValidPath(name) && !strings.ContainsAny(name, `\:`)
}

// Evidence returns the canonical path to an existing regular file below root.
func Evidence(root, factPath string) (string, error) {
	if root == "" || !ValidEvidencePath(factPath) {
		return "", errors.New("invalid relative evidence path")
	}
	base, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	base, err = filepath.EvalSymlinks(base)
	if err != nil {
		return "", err
	}
	target, err := filepath.EvalSymlinks(filepath.Join(base, filepath.FromSlash(factPath)))
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(base, target)
	if err != nil || !filepath.IsLocal(rel) {
		return "", errors.New("evidence escapes the data root")
	}
	info, err := os.Stat(target)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("evidence must be a regular file")
	}
	return target, nil
}

var component = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

// Cache returns the job directory for a fact digest, job name and version.
func Cache(root, digest, job, version string) (string, error) {
	digest, err := Digest(digest)
	if err != nil {
		return "", err
	}
	for _, part := range []string{job, version} {
		if !component.MatchString(part) || strings.HasSuffix(part, ".") || !filepath.IsLocal(part) {
			return "", errors.New("invalid job name or version")
		}
	}
	if root == "" {
		return "", errors.New("empty cache root")
	}
	return filepath.Join(root, digest, job, version), nil
}

// Digest validates and normalizes a SHA256 content key.
func Digest(digest string) (string, error) {
	if len(digest) != 2*sha256.Size {
		return "", errors.New("expected a 64 digit SHA256 digest")
	}
	if _, err := hex.DecodeString(digest); err != nil {
		return "", err
	}
	return strings.ToLower(digest), nil
}
