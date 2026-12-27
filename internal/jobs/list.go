package jobs

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/resolver"
)

// Entry is one verified-size published ok entry found in the cache.
type Entry struct {
	Hash     string
	Manifest Manifest
	ModTime  time.Time
}

// ListJob lists every published ok entry under v1/<job> whose output file
// exists and matches Manifest.OutputBytes. It reads only manifests and stats
// outputs, taking no heavy slot and hashing nothing. Damaged or incomplete
// entries are skipped.
func (s *Store) ListJob(job string) ([]Entry, error) {
	if !validJobName(job) {
		return nil, errors.New("invalid job name")
	}
	dir := filepath.Join("v1", job)
	dentries, err := fs.ReadDir(s.root.FS(), dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]Entry, 0, len(dentries))
	for _, d := range dentries {
		if !d.IsDir() || !validHashDir(d.Name()) {
			continue
		}
		e, ok := s.readEntry(job, d.Name())
		if ok {
			out = append(out, e)
		}
	}
	return out, nil
}

// OpenByHash opens a published ok output under v1/<job>/<hash> without hashing
// it or taking the heavy slot. Returns (nil, Manifest{}, os.ErrNotExist) when
// absent, damaged, failed, or mismatched.
func (s *Store) OpenByHash(job, hash string) (*os.File, Manifest, error) {
	if !validJobName(job) || !validHashDir(hash) {
		return nil, Manifest{}, os.ErrNotExist
	}
	e, ok := s.readEntry(job, hash)
	if !ok {
		return nil, Manifest{}, os.ErrNotExist
	}
	f, err := s.root.Open(filepath.Join("v1", job, hash, "output"))
	if err != nil {
		return nil, Manifest{}, err
	}
	info, err := f.Stat()
	if err != nil || info.Size() != e.Manifest.OutputBytes {
		return nil, Manifest{}, errors.Join(err, f.Close(), os.ErrNotExist)
	}
	return f, e.Manifest, nil
}

func (s *Store) readEntry(job, hash string) (Entry, bool) {
	entryDir := filepath.Join("v1", job, hash)
	mPath := filepath.Join(entryDir, "manifest.json")
	info, err := s.root.Stat(mPath)
	if err != nil {
		return Entry{}, false
	}
	data, err := s.root.ReadFile(mPath)
	if err != nil {
		return Entry{}, false
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return Entry{}, false
	}
	if m.Result != "ok" || m.Job != job || m.OutputSHA256 == "" {
		return Entry{}, false
	}
	if normalized(m.Key) != entryDir {
		return Entry{}, false
	}
	oInfo, err := s.root.Stat(filepath.Join(entryDir, "output"))
	if err != nil || !oInfo.Mode().IsRegular() || oInfo.Size() != m.OutputBytes {
		return Entry{}, false
	}
	return Entry{Hash: hash, Manifest: m, ModTime: info.ModTime()}, true
}

func validJobName(job string) bool {
	k := resolver.Key{Source: strings.Repeat("0", 64), Job: job, Version: "1"}
	_, err := k.Path()
	return err == nil
}

func validHashDir(hash string) bool {
	if len(hash) != 2*sha256.Size || hash != strings.ToLower(hash) {
		return false
	}
	_, err := hex.DecodeString(hash)
	return err == nil
}

// EntryHash returns the 64-hex directory name of key.
func EntryHash(k resolver.Key) (string, error) {
	p, err := k.Path()
	if err != nil {
		return "", err
	}
	parts := strings.Split(filepath.ToSlash(p), "/")
	if len(parts) != 3 {
		return "", fmt.Errorf("unexpected key path %q", p)
	}
	return parts[2], nil
}
