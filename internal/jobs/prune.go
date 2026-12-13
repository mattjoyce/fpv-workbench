package jobs

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"
)

// ShowSchema names the cache show report in the CLI contract.
const ShowSchema = "workbench.cache.show/1"

// Summary describes the current cache layout, including unpublished temp bytes.
// It is the cache show report: the command fills in Version, OK and Error.
type Summary struct {
	Schema   string `json:"schema"`
	Version  string `json:"version"`
	OK       bool   `json:"ok"`
	Error    string `json:"error,omitempty"`
	Bytes    int64  `json:"bytes"`
	Entries  int    `json:"entries"`
	Failures int    `json:"failures"`
	// Damaged counts manifests that cannot be read. The next run of the job
	// replaces them.
	Damaged int `json:"damaged,omitempty"`
	// Filesystem names what the cache directory is on. A Linux filesystem the
	// program does not know is shown with its statfs magic number.
	Filesystem string `json:"filesystem"`
	// Wedged is why the heavy slot is refusing work. Remove heavy.wedged
	// from the cache directory once the stuck tool is gone.
	Wedged string `json:"wedged,omitempty"`
}

// Show totals published entries and disk contents under v1.
func (s *Store) Show() (Summary, error) {
	r := Summary{Schema: ShowSchema}
	wedged, err := s.Wedged()
	if err != nil {
		return r, err
	}
	r.Wedged = wedged
	if r.Filesystem, err = s.filesystemName(); err != nil {
		return r, err
	}
	err = fs.WalkDir(s.root.FS(), "v1", func(path string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		r.Bytes += info.Size()
		if d.Name() == "manifest.json" {
			data, err := s.root.ReadFile(path)
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			var m Manifest
			if json.Unmarshal(data, &m) != nil || (m.Result != "ok" && m.Result != "failed") {
				r.Damaged++
				return nil
			}
			r.Entries++
			if m.Result == "failed" {
				r.Failures++
			}
		}
		return nil
	})
	return r, err
}

// Prune removes entry directories last changed before cutoff and says how many
// it removed. A zero cutoff selects all.
func (s *Store) Prune(cutoff time.Time) (removed int, err error) {
	if err = s.checkMarker(); errors.Is(err, fs.ErrNotExist) {
		return 0, fmt.Errorf("%w: %s has no %s", ErrNotCache, s.root.Name(), markerName)
	} else if err != nil {
		return 0, err
	}
	lock, err := s.slot()
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, releaseSlot(lock, false)) }()
	err = fs.WalkDir(s.root.FS(), "v1", func(path string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !d.IsDir() || strings.Count(path, "/") != 2 {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if cutoff.IsZero() || info.ModTime().Before(cutoff) {
			if err = s.root.RemoveAll(path); err != nil {
				return err
			}
			removed++
		}
		return fs.SkipDir
	})
	return removed, err
}

func (s *Store) filesystemName() (string, error) {
	f, err := s.root.Open(".")
	if err != nil {
		return "", err
	}
	kind, err := filesystem(f)
	return kind, errors.Join(err, f.Close())
}
