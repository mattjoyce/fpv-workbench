package session

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/mattjoyce/fpv-workbench/internal/resolver"
)

// Evidence describes one regular file. Path is relative to the configured data root.
// SHA256 is the declared digest, empty for a file outside the manifests.
type Evidence struct {
	Path, SHA256 string
	Size         int64
}

// ReadFolder reads the ingest file, checksums and file metadata for flights/<name>.
func ReadFolder(dataRoot, name string) (result Folder, err error) {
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
	for missing := range digests {
		return nil, fmt.Errorf("manifest names missing evidence: %s", missing)
	}
	slices.SortFunc(files, func(a, b Evidence) int { return cmp.Compare(a.Path, b.Path) })
	return files, nil
}

func readSums(manifest string, raw []byte, digests map[string]string) error {
	for i, line := range bytes.Split(raw, []byte{'\n'}) {
		s := strings.TrimSuffix(string(line), "\r")
		if s == "" {
			continue
		}
		digest, name, ok := strings.Cut(s, " ")
		if !ok || len(name) < 2 || (name[0] != ' ' && name[0] != '*') || !resolver.ValidEvidencePath(name[1:]) {
			return fmt.Errorf("%s line %d: invalid checksum entry", manifest, i+1)
		}
		digest, err := resolver.Digest(digest)
		if err != nil {
			return fmt.Errorf("%s line %d: %w", manifest, i+1, err)
		}
		key := path.Join(path.Dir(manifest), name[1:])
		if _, exists := digests[key]; exists {
			return fmt.Errorf("%s line %d: duplicate evidence %s", manifest, i+1, key)
		}
		digests[key] = digest
	}
	return nil
}
