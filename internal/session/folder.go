package session

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"

	"github.com/mattjoyce/fpv-workbench/internal/resolver"
)

// Evidence describes one regular file. Path is relative to the configured data root.
// SHA256 is the declared digest, empty for a file outside the manifests.
type Evidence struct {
	Path, SHA256 string
	Size         int64
}

// ErrUnreadable marks a folder the filesystem failed to read: an I/O error, a
// stale handle, a permission refused. Such a failure is the machine's, and a
// retry may help. Every other error of ReadFolder is the input's: a session
// that is not there, or a folder whose contents are not valid evidence.
var ErrUnreadable = errors.New("session folder unreadable")

// unreadable keeps the filesystem's message and matches ErrUnreadable too.
type unreadable struct{ error }

func (u unreadable) Unwrap() []error { return []error{ErrUnreadable, u.error} }

// classify marks a filesystem failure as ErrUnreadable. A path that is not
// there, or that is not a directory where one should be, is the input's.
func classify(err error) error {
	var errno syscall.Errno
	if err == nil || !errors.As(err, &errno) || errors.Is(err, fs.ErrNotExist) || errno == syscall.ENOTDIR {
		return err
	}
	return unreadable{err}
}

// ReadFolder reads the ingest file, checksums and file metadata for flights/<name>.
// A filesystem failure while reading matches ErrUnreadable.
func ReadFolder(dataRoot, name string) (result Folder, err error) {
	defer func() { err = classify(err) }()
	if !resolver.ValidEvidencePath(name) || strings.Contains(name, "/") {
		return Folder{}, errors.New("expected a session folder name")
	}
	root, err := os.OpenRoot(dataRoot)
	if err != nil {
		return Folder{}, err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	folder, err := root.OpenRoot(path.Join("flights", name))
	if err != nil {
		return Folder{}, err
	}
	defer func() { err = errors.Join(err, folder.Close()) }()
	m, err := readMetadata(folder)
	if err != nil {
		return Folder{}, err
	}
	dir, err := folder.OpenRoot("evidence")
	if err != nil {
		return Folder{}, err
	}
	defer func() { err = errors.Join(err, dir.Close()) }()
	files, err := inventory(dir.FS(), path.Join("flights", name, "evidence"))
	if err != nil {
		return Folder{}, err
	}
	return Folder{"session:" + name, files, m}, nil
}

func readMetadata(folder *os.Root) (Metadata, error) {
	const name = "session.yaml"
	info, err := folder.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return Metadata{}, nil
	}
	if err != nil {
		return Metadata{}, err
	}
	if !info.Mode().IsRegular() {
		return Metadata{}, errors.New("session.yaml must be a regular file")
	}
	raw, err := folder.ReadFile(name)
	if err != nil {
		return Metadata{}, err
	}
	m, err := parseMetadata(raw)
	if err != nil {
		return Metadata{}, fmt.Errorf("%s: %w", name, err)
	}
	return m, nil
}

func inventory(dir fs.FS, prefix string) ([]Evidence, error) {
	digests := make(map[string]string)
	var files []Evidence
	err := fs.WalkDir(dir, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if name != "." && strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("expected regular evidence file: %s", name)
		}
		if d.Name() == "SHA256SUMS" {
			raw, err := fs.ReadFile(dir, name)
			if err != nil {
				return err
			}
			return readSums(name, raw, digests)
		}
		if !resolver.ValidEvidencePath(name) {
			return fmt.Errorf("invalid evidence path %q", name)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		files = append(files, Evidence{Path: name, Size: info.Size()})
		return nil
	})
	if err != nil {
		return nil, err
	}
	for i, file := range files {
		files[i].SHA256 = digests[file.Path]
		delete(digests, file.Path)
		files[i].Path = path.Join(prefix, file.Path)
	}
	if len(digests) > 0 {
		return nil, missingEvidence(digests)
	}
	slices.SortFunc(files, func(a, b Evidence) int { return cmp.Compare(a.Path, b.Path) })
	return files, nil
}

// missingEvidence names the manifest entries that have no file. The error is the
// same on every run: the names are sorted, and a long list is cut short.
func missingEvidence(digests map[string]string) error {
	const shown = 5
	names := slices.Sorted(maps.Keys(digests))
	more := ""
	if len(names) > shown {
		more = fmt.Sprintf(" and %d more", len(names)-shown)
		names = names[:shown]
	}
	return fmt.Errorf("manifest names missing evidence: %s%s", strings.Join(names, ", "), more)
}

func readSums(manifest string, raw []byte, digests map[string]string) error {
	for i, line := range bytes.Split(raw, []byte{'\n'}) {
		s := strings.TrimSuffix(string(line), "\r")
		if s == "" {
			continue
		}
		digest, name, ok := strings.Cut(s, " ")
		if !ok || len(name) < 2 || (name[0] != ' ' && name[0] != '*') {
			return fmt.Errorf("%s line %d: invalid checksum entry", manifest, i+1)
		}
		// sha256sum run as `sha256sum ./*` writes names with a ./ prefix.
		name = name[1:]
		for strings.HasPrefix(name, "./") {
			name = name[2:]
		}
		if !resolver.ValidEvidencePath(name) {
			return fmt.Errorf("%s line %d: invalid checksum entry", manifest, i+1)
		}
		digest, err := resolver.Digest(digest)
		if err != nil {
			return fmt.Errorf("%s line %d: %w", manifest, i+1, err)
		}
		key := path.Join(path.Dir(manifest), name)
		if _, exists := digests[key]; exists {
			return fmt.Errorf("%s line %d: duplicate evidence %s", manifest, i+1, key)
		}
		digests[key] = digest
	}
	return nil
}
