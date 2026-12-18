package clean

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// ErrOutputRefused means the destination could change source evidence.
var ErrOutputRefused = errors.New("clean output refused")

func safeOutput(dataRoot, input, output string) (string, error) {
	out, err := outsideData(dataRoot, output)
	if err != nil {
		return "", err
	}
	in, err := resolvePath(input)
	if err != nil {
		return "", err
	}
	i, inErr := os.Stat(in)
	o, outErr := os.Stat(out)
	if in == out || inErr == nil && outErr == nil && os.SameFile(i, o) {
		return "", fmt.Errorf("%w: input and output name the same file", ErrOutputRefused)
	}
	return out, nil
}

// outsideData checks spelling, resolved symlinks and filesystem identity. The
// last check also handles case-insensitive filesystems. Missing output parents
// are resolved against their nearest existing ancestor before creating anything.
func outsideData(dataRoot, destination string) (string, error) {
	if dataRoot == "" || destination == "" {
		return "", errors.New("data root and destination are required")
	}
	rootAbs, err := filepath.Abs(dataRoot)
	if err != nil {
		return "", err
	}
	outAbs, err := filepath.Abs(destination)
	if err != nil {
		return "", err
	}
	root, err := resolvePath(rootAbs)
	if err != nil {
		return "", err
	}
	out, err := resolvePath(outAbs)
	if err != nil {
		return "", err
	}
	for _, pair := range [][2]string{{rootAbs, outAbs}, {root, out}} {
		if rel, err := filepath.Rel(pair[0], pair[1]); err == nil && filepath.IsLocal(rel) {
			return "", fmt.Errorf("%w: destination is under the configured data root", ErrOutputRefused)
		}
	}
	rootInfo, err := os.Stat(root)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return "", err
	}
	for dir := out; ; dir = filepath.Dir(dir) {
		info, err := os.Stat(dir)
		if err == nil && os.SameFile(info, rootInfo) {
			return "", fmt.Errorf("%w: destination resolves under the configured data root", ErrOutputRefused)
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		if dir == filepath.Dir(dir) {
			return out, nil
		}
	}
}

func resolvePath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	var tail []string
	for cur := abs; ; cur = filepath.Dir(cur) {
		real, err := filepath.EvalSymlinks(cur)
		if err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				real = filepath.Join(real, tail[i])
			}
			return real, nil
		}
		// A dangling symlink must not be treated as a new output leaf.
		if info, lerr := os.Lstat(cur); lerr == nil && info.Mode()&os.ModeSymlink != 0 {
			return "", err
		}
		if !errors.Is(err, fs.ErrNotExist) || cur == filepath.Dir(cur) {
			return "", err
		}
		tail = append(tail, filepath.Base(cur))
	}
}
