// Package writer is the one place the workbench writes a proposal into the fpv
// folder, the error kernel of rung 3.3 (review 1.4 A7). Everything before it,
// measuring, reading Anam and diffing, may crash; this does not run on a partial
// result and it writes nothing it has not been told is whole.
//
// Its rules are few. A path is allowed only if it is one proposal file's name in
// the folder of its date under the target root; nothing under a folder called
// evidence is ever written; a symlink on the way is refused; a file is written
// whole or not at all, by a temp file made in the target's own directory and
// renamed over it; an empty file is never written; and bytes that equal what is
// there are not written again, so a rerun does not touch the share.
package writer

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/config"
)

// Outcome says what a Write did.
type Outcome string

// The outcomes of a write.
const (
	// Written means the file now holds the bytes, as a new file or a replaced one.
	Written Outcome = "written"
	// Unchanged means the file already held exactly these bytes and was not touched.
	Unchanged Outcome = "unchanged"
)

// ErrRefused marks a path or content the writer will not write.
var ErrRefused = errors.New("writer refused")

// name is the one shape of a proposal file: workbench-<session>-<source>.jsonl.
// The session id begins with its date, and the file lives in the folder of that
// date, so two sessions on one day share a folder and not a name (review 3.3 H7).
var name = regexp.MustCompile(`^workbench-(\d{4}-\d{2}-\d{2})-[a-z0-9][a-z0-9-]*\.jsonl$`)

// folder is the name of a date's folder.
var folder = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// Writer writes under one target root. The root is chosen by the caller: the
// fpv folder's anam/out in production, and a scratch folder in every test and
// every run of rung 3.3.
type Writer struct{ root string }

// New returns a writer for the root, which must be an existing directory. The
// root is made absolute and every symlink on it is followed, to the deepest
// folder that exists, before the check for a folder called evidence: so `.` from
// inside an evidence folder, and a link that points into one, are refused as the
// folder they name. The root itself may be reached through a symlink, as a temp
// folder on a Mac is; nothing below it may be.
//
// The reads of the root run under the deadline, as the data root's do, since a
// hung mount blocks a stat that no context reaches. A deadline of zero or less is
// 30 seconds. A root that does not answer is config.ErrNotAnswering.
func New(root string, deadline time.Duration) (*Writer, error) {
	if root == "" {
		return nil, fmt.Errorf("%w: no target folder", ErrRefused)
	}
	if deadline <= 0 {
		deadline = 30 * time.Second
	}
	type target struct {
		path string
		info os.FileInfo
	}
	got, err := config.Within("target folder "+root, deadline, func() (target, error) {
		abs, err := resolve(root)
		if err != nil {
			return target{}, err
		}
		info, err := os.Stat(abs)
		return target{abs, info}, err
	})
	if err != nil {
		if errors.Is(err, config.ErrNotAnswering) {
			return nil, err
		}
		return nil, fmt.Errorf("target folder: %w", err)
	}
	for _, p := range []string{filepath.Clean(root), got.path} {
		if underEvidence(p) {
			return nil, fmt.Errorf("%w: the target %s is under evidence, which the workbench never writes (it is %s)", ErrRefused, root, got.path)
		}
	}
	if !got.info.IsDir() {
		return nil, fmt.Errorf("%w: the target %s is not a folder", ErrRefused, root)
	}
	return &Writer{root: got.path}, nil
}

func underEvidence(p string) bool {
	for _, part := range strings.Split(filepath.ToSlash(p), "/") {
		if strings.EqualFold(part, "evidence") {
			return true
		}
	}
	return false
}

// resolve makes the path absolute and follows every symlink on it. A part that
// does not exist yet is kept as written, after the deepest ancestor that does
// exist has been resolved, so a target that is not there is judged by where it
// would be.
func resolve(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	var tail []string
	for cur := abs; ; {
		real, err := filepath.EvalSymlinks(cur)
		if err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				real = filepath.Join(real, tail[i])
			}
			return real, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", err
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

// Allowed checks a path relative to the root against the allow-list. It is the
// whole of the policy for a path, and Write calls it first.
func Allowed(rel string) error {
	if rel != path.Clean(rel) || path.IsAbs(rel) {
		return fmt.Errorf("%w: %q is not a clean relative path", ErrRefused, rel)
	}
	parts := strings.Split(rel, "/")
	for _, p := range parts {
		if strings.EqualFold(p, "evidence") {
			return fmt.Errorf("%w: %q is under evidence, which the workbench never writes", ErrRefused, rel)
		}
	}
	if len(parts) != 2 || !folder.MatchString(parts[0]) {
		return fmt.Errorf("%w: %q is not <date>/<file>", ErrRefused, rel)
	}
	m := name.FindStringSubmatch(parts[1])
	if m == nil {
		return fmt.Errorf("%w: %q is not a proposal file name", ErrRefused, rel)
	}
	if m[1] != parts[0] {
		return fmt.Errorf("%w: %q is in the folder of another date than its name", ErrRefused, rel)
	}
	return nil
}

// Write puts data at rel under the root. data must be whole lines and not empty,
// since anam_submit.py crashes on a file with no envelope.
func (w *Writer) Write(rel string, data []byte) (Outcome, error) {
	if err := Allowed(rel); err != nil {
		return "", err
	}
	if len(bytes.TrimSpace(data)) == 0 || data[len(data)-1] != '\n' {
		return "", fmt.Errorf("%w: a proposal file is never empty and ends in a newline", ErrRefused)
	}
	root, err := os.OpenRoot(w.root)
	if err != nil {
		return "", err
	}
	defer func() { _ = root.Close() }()
	dir, file := path.Split(rel)
	dir = strings.TrimSuffix(dir, "/")
	if err := ensureFolder(root, dir); err != nil {
		return "", err
	}
	if same, err := holds(root, rel, data); err != nil || same {
		if err != nil {
			return "", err
		}
		return Unchanged, nil
	}
	tmp := path.Join(dir, "."+file+".tmp-"+fmt.Sprint(os.Getpid())+"-"+random())
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return "", err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = root.Rename(tmp, rel)
	}
	if err != nil {
		_ = root.Remove(tmp)
		return "", err
	}
	// Some shares promise less than a local disk about a folder sync. The rename
	// is what keeps a reader from seeing half a file, so a sync that is refused
	// is not an error.
	if d, err := root.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	sweep(root, dir, file, tmp)
	return Written, nil
}

// ensureFolder makes the date's folder if it is not there, and refuses one that
// is a symlink or a file.
func ensureFolder(root *os.Root, dir string) error {
	info, err := root.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		// Another writer may make the folder between the look and the make, so
		// a folder that now exists is looked at again rather than refused.
		if err = root.Mkdir(dir, 0o755); !errors.Is(err, fs.ErrExist) {
			return err
		}
		info, err = root.Lstat(dir)
	}
	switch {
	case err != nil:
		return err
	case info.Mode()&fs.ModeSymlink != 0 || !info.IsDir():
		return fmt.Errorf("%w: %s is not a plain folder", ErrRefused, dir)
	}
	return nil
}

// holds says whether the target already holds data. A target that is not a
// plain file is refused.
func holds(root *os.Root, rel string, data []byte) (bool, error) {
	info, err := root.Lstat(rel)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("%w: %s is not a plain file", ErrRefused, rel)
	}
	old, err := root.ReadFile(rel)
	if err != nil {
		return false, err
	}
	return bytes.Equal(old, data), nil
}

// staleTemp is how long a temp file must sit untouched before sweep takes it
// for a dead run's. A live writer finishes its file in seconds, and nothing
// serialises two writers of one target, so a young temp file may be another
// process's in the middle of its write.
const staleTemp = 10 * time.Minute

// sweep removes the temp files an earlier run of this same target left behind,
// and only those: a name that is this target's temp name, older than staleTemp.
func sweep(root *os.Root, dir, file, keep string) {
	d, err := root.Open(dir)
	if err != nil {
		return
	}
	names, _ := d.Readdirnames(-1)
	_ = d.Close()
	prefix := "." + file + ".tmp-"
	for _, n := range names {
		p := path.Join(dir, n)
		if !strings.HasPrefix(n, prefix) || p == keep {
			continue
		}
		if info, err := root.Lstat(p); err == nil && time.Since(info.ModTime()) > staleTemp {
			_ = root.Remove(p)
		}
	}
}

func random() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "0"
	}
	return hex.EncodeToString(b[:])
}
