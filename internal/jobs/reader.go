package jobs

import (
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/mattjoyce/fpv-workbench/internal/resolver"
)

// Reader reads a cache and changes nothing in it: it makes no directory,
// writes no marker and takes no slot. It is what a command that only inspects
// the cache opens, so that looking at a directory never claims it for Prune.
type Reader struct{ s *Store }

// OpenReader opens the cache at path to read. A directory that is not there
// is fs.ErrNotExist. An empty directory is an empty cache. A directory whose
// marker names another layout, or that has no marker and holds files this
// program did not make, is ErrNotCache. A cache on a remote filesystem is
// refused, as Open refuses it.
func OpenReader(path string) (*Reader, error) {
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	s := &Store{root: root}
	if err := s.readable(); err != nil {
		return nil, errors.Join(err, root.Close())
	}
	return &Reader{s}, nil
}

// readable checks the filesystem and the marker without writing.
func (s *Store) readable() error {
	kind, err := s.filesystemName()
	if err != nil {
		return err
	}
	if err := checkLocal(s.root.Name(), kind); err != nil {
		return err
	}
	err = s.checkMarker()
	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if !s.looksLikeCache() {
		return fmt.Errorf("%w: %s has no %s and holds files this program did not make", ErrNotCache, s.root.Name(), markerName)
	}
	return nil
}

// Lookup reads a published result, as Store.Lookup does.
func (r *Reader) Lookup(k resolver.Key) (Manifest, error) { return r.s.Lookup(k) }

// Verify reads a published result and, for an ok result, checks that its
// output is the file the manifest describes, as a cached run would before
// reusing it. A missing, truncated or altered output, like a manifest that
// cannot be believed, is ErrDamaged. It reads the output once.
func (r *Reader) Verify(k resolver.Key) (Manifest, error) {
	m, err := r.s.Lookup(k)
	if err != nil {
		return Manifest{}, err
	}
	if err := r.s.verified(k, m); err != nil {
		return Manifest{}, err
	}
	return m, nil
}

// OpenOutput opens the output of an ok result to read, as Store.OpenOutput does.
// It does not check the output against its manifest; Verify does.
func (r *Reader) OpenOutput(k resolver.Key) (*os.File, error) { return r.s.OpenOutput(k) }

// Wedged says why the heavy slot is refusing work, as Store.Wedged does.
func (r *Reader) Wedged() (string, error) { return r.s.Wedged() }

// Show totals the cache, as Store.Show does.
func (r *Reader) Show() (Summary, error) { return r.s.Show() }

// Close releases the directory handle.
func (r *Reader) Close() error { return r.s.Close() }

// ShowAt totals the cache at path without changing it. A cache directory that
// is not made yet is an empty cache, on the filesystem of the nearest
// directory above it that exists, where Open would make it; a remote one is
// refused there, as Open would refuse it.
func ShowAt(path string) (Summary, error) { return showAt(path, dirKind) }

func showAt(path string, kindOf func(dir string) (string, error)) (summary Summary, err error) {
	r, err := OpenReader(path)
	if errors.Is(err, fs.ErrNotExist) {
		kind, err := kindOf(nearest(path))
		if err == nil {
			err = checkLocal(path, kind)
		}
		return Summary{Schema: ShowSchema, Filesystem: kind}, err
	}
	if err != nil {
		return Summary{Schema: ShowSchema}, err
	}
	defer func() { err = errors.Join(err, r.Close()) }()
	return r.Show()
}
