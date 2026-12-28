// Package remote implements the allow-listed job contract and HTTP client for
// running workbench commands on a remote workbench serve instance.
package remote

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const maxTokenBytes = 4 << 10

// DefaultTokenRelPath is the default path under the user's home directory for
// the remote job API bearer token.
const DefaultTokenRelPath = ".config/secrets/fpv-workbench/jobs.token" //nolint:gosec // Path to the token file, not a secret value.

// ErrTokenMissing reports a missing, unreadable, empty, or malformed token file.
var ErrTokenMissing = errors.New("jobs token unavailable")

// ReadToken reads a single-line bearer token from path. Errors name only the
// base filename and never include token bytes.
func ReadToken(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", fmt.Errorf("%w: no token file configured", ErrTokenMissing)
	}
	name := filepath.Base(path)
	f, err := os.Open(path) //nolint:gosec // Caller configures the token file path.
	if err != nil {
		return "", fmt.Errorf("%w: token file %s is missing or unreadable", ErrTokenMissing, name)
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxTokenBytes+1))
	if closeErr := f.Close(); err != nil || closeErr != nil {
		return "", fmt.Errorf("%w: token file %s is unreadable", ErrTokenMissing, name)
	}
	token := strings.TrimSpace(string(raw))
	switch {
	case len(raw) > maxTokenBytes:
		return "", fmt.Errorf("%w: token file %s is too large", ErrTokenMissing, name)
	case token == "":
		return "", fmt.Errorf("%w: token file %s is empty", ErrTokenMissing, name)
	case strings.ContainsAny(token, "\r\n"):
		return "", fmt.Errorf("%w: token file %s is not a single line", ErrTokenMissing, name)
	}
	return token, nil
}

// TokensEqual compares two bearer tokens in constant time.
func TokensEqual(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// DefaultTokenPath returns ~/.config/secrets/fpv-workbench/jobs.token.
func DefaultTokenPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("%w: cannot determine home directory: %w", ErrTokenMissing, err)
	}
	return filepath.Join(home, DefaultTokenRelPath), nil
}

// ExpandPath expands a leading ~/ to the user's home directory.
func ExpandPath(path string) (string, error) {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("expand path: %w", err)
		}
		if path == "~" {
			return home, nil
		}
		return filepath.Join(home, path[2:]), nil
	}
	return path, nil
}
