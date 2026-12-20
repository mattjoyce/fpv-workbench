// Package jobs runs one derived job at a time and keeps the results on local disk.
package jobs

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/mattjoyce/fpv-workbench/internal/resolver"
)

// Store holds a rooted handle to the machine cache.
type Store struct {
	root *os.Root
	// env is the template for each job's tool environment. Tests change it.
	env toolEnv
}

// Open creates a cache on local disk. The filesystem is checked before anything
// is created, so a cache on the NAS is refused and left untouched.
func Open(path string) (*Store, error) { return open(path, dirKind) }

func open(path string, kindOf func(dir string) (string, error)) (*Store, error) {
	if err := checkLocalDir(path, kindOf); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(path, 0700); err != nil { //nolint:gosec // The machine config selects the cache root.
		return nil, err
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	s := &Store{root: root, env: toolEnv{bound: defaultBound}}
	if err = s.claim(); err != nil {
		return nil, errors.Join(err, root.Close())
	}
	return s, nil
}

const (
	// markerName is the file that says a directory is a workbench cache. Prune
	// deletes entries below v1 and trusts nothing else, so it refuses a
	// directory without the marker.
	markerName = ".fpv-workbench-cache"
	// markerBody names the layout. A change to the layout changes it.
	markerBody = "fpv-workbench cache layout 1\n"
)

// ErrNotCache means a directory is not a workbench cache: it has no marker, or
// the marker names another layout, and its contents are not ours to delete.
var ErrNotCache = errors.New("not a workbench cache")

// claim writes the marker into an empty directory, or into one that holds only
// what this program makes. Any other directory without a marker is somebody
// else's, and is refused, so a cache_dir that points at a source tree is
// never pruned.
func (s *Store) claim() error {
	err := s.checkMarker()
	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if !s.looksLikeCache() {
		return fmt.Errorf("%w: %s has no %s and holds files this program did not make", ErrNotCache, s.root.Name(), markerName)
	}
	return s.root.WriteFile(markerName, []byte(markerBody), 0o600)
}

// checkMarker is fs.ErrNotExist when there is no marker, ErrNotCache when it
// names another layout, and nil when it is ours.
func (s *Store) checkMarker() error {
	data, err := s.root.ReadFile(markerName)
	if err != nil {
		return err
	}
	if string(data) != markerBody {
		return fmt.Errorf("%w: %s holds another layout (%q)", ErrNotCache, s.root.Name(), strings.TrimSpace(string(data)))
	}
	return nil
}

// looksLikeCache reports whether the directory is empty or holds only what an
// earlier version made: the lock, the wedge marker, scratch space and entries
// at v1/<job>/<64 hex digits>.
func (s *Store) looksLikeCache() bool {
	top, err := fs.ReadDir(s.root.FS(), ".")
	if err != nil {
		return false
	}
	for _, e := range top {
		switch e.Name() {
		case "heavy.lock", wedgeFile, "tmp":
		case "v1":
			if !s.entriesLookRight() {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func (s *Store) entriesLookRight() bool {
	jobs, err := fs.ReadDir(s.root.FS(), "v1")
	if err != nil {
		return false
	}
	for _, job := range jobs {
		entries, err := fs.ReadDir(s.root.FS(), "v1/"+job.Name())
		if err != nil || !job.IsDir() {
			return false
		}
		for _, e := range entries {
			if _, err := hex.DecodeString(e.Name()); err != nil || len(e.Name()) != 2*sha256.Size || !e.IsDir() {
				return false
			}
		}
	}
	return true
}

// CheckLocal refuses a cache directory on a remote filesystem. It asks about the
// directory, or about the nearest ancestor that exists when the directory is not
// made yet, and creates nothing. Callers run it before any MkdirAll.
func CheckLocal(path string) error { return checkLocalDir(path, dirKind) }

func checkLocalDir(path string, kindOf func(dir string) (string, error)) error {
	kind, err := kindOf(nearest(path))
	if err != nil {
		return err
	}
	return checkLocal(path, kind)
}

// nearest is path, or the nearest directory above it that exists.
func nearest(path string) string {
	dir := filepath.Clean(path)
	for {
		if _, err := os.Stat(dir); err == nil { //nolint:gosec,nolintlint // The machine config selects the cache root.
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return dir
		}
		dir = parent
	}
}

// dirKind names the filesystem a directory is on.
func dirKind(dir string) (string, error) {
	f, err := os.Open(dir) //nolint:gosec // The machine config selects the cache root.
	if err != nil {
		return "", err
	}
	kind, err := filesystem(f)
	return kind, errors.Join(err, f.Close())
}

// remoteKinds are the filesystems that live on another machine.
var remoteKinds = []string{"nfs", "smbfs", "cifs", "afpfs", "9p", "ceph", "afs", "remote"}

func checkLocal(path, kind string) error {
	if strings.Contains(kind, "fuse") || slices.Contains(remoteKinds, kind) {
		return fmt.Errorf("cache %q requires local disk, found %s", path, kind)
	}
	return nil
}

// Close releases the directory handle after its queues have stopped.
func (s *Store) Close() error { return s.root.Close() }

// Manifest records the inputs and outcome of a completed job.
type Manifest struct {
	resolver.Key
	Result string `json:"result"`
	Reason string `json:"reason,omitempty"`
	// Retryable marks a failure the environment caused: a timeout, a full disk,
	// or an input that could not be read. The same inputs may succeed later, so
	// the next request derives it again. A failure without it is the input's own,
	// and stays until the key changes or the caller asks to retry.
	Retryable bool `json:"retryable,omitempty"`
	// OutputBytes and OutputSHA256 describe the output of an ok result, so a
	// truncated or altered file is noticed and derived again.
	OutputBytes  int64  `json:"output_bytes,omitempty"`
	OutputSHA256 string `json:"output_sha256,omitempty"`
}

type transientError struct{ error }

func (t transientError) Unwrap() error { return t.error }

// Transient marks an error as the environment's doing, such as an input file the
// share could not deliver. The job's result is then Retryable.
func Transient(err error) error {
	if err == nil {
		return nil
	}
	return transientError{err}
}

// IsTransient says whether an error, or one it wraps, was marked Transient.
func IsTransient(err error) bool {
	var t transientError
	return errors.As(err, &t)
}

type refusedError struct{ error }

func (r refusedError) Unwrap() error { return r.error }

// Refuse marks an error as a refusal: the job read its input and found it is
// not the input it was asked to derive from, such as a file whose bytes are not
// the digest the manifest declares for it. The queue stores nothing for a
// refused job, neither an output nor a failed result, and returns the error to
// the caller, who reports it. The next request reads the input again, so a file
// put right is derived from, and a file left wrong is refused each time.
func Refuse(err error) error {
	if err == nil {
		return nil
	}
	return refusedError{err}
}

// IsRefused says whether an error, or one it wraps, was marked by Refuse.
func IsRefused(err error) bool {
	var r refusedError
	return errors.As(err, &r)
}

// retryable says whether a failure belongs to the environment: a job that ran out
// of time or disk, one that marked its error Transient, or a tool killed from
// outside. The workbench stops a tool only when the job times out or the caller
// cancels, and both are reported before this is asked, so a tool ended by
// SIGKILL, SIGTERM or SIGHUP was killed from outside, as the out-of-memory
// killer or a shutdown does. A tool that crashed (SIGSEGV, SIGBUS, SIGABRT,
// SIGFPE, SIGILL or any other signal) did so on its input, as a decoder does on
// a malformed log, so that failure is the input's and a retry gives the same.
func retryable(err error) bool {
	var t transientError
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if ws, ok := exit.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return killedFromOutside(ws.Signal())
		}
	}
	return errors.As(err, &t) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT)
}

// killedFromOutside says whether a signal is one another process sends to stop
// a tool, rather than one a tool raises on itself when it crashes.
func killedFromOutside(sig syscall.Signal) bool {
	switch sig {
	case syscall.SIGKILL, syscall.SIGTERM, syscall.SIGHUP:
		return true
	}
	return false
}

// ErrDamaged means a manifest exists but cannot be believed: it does not parse,
// names no known result, or belongs to another key. A damaged entry is derived
// again and overwritten.
var ErrDamaged = errors.New("damaged cache manifest")

// Lookup reads a published result without taking the heavy slot. A manifest
// that cannot be believed is ErrDamaged.
func (s *Store) Lookup(k resolver.Key) (Manifest, error) {
	path, err := k.Path()
	if err != nil {
		return Manifest{}, err
	}
	data, err := s.root.ReadFile(filepath.Join(path, "manifest.json"))
	if err != nil {
		return Manifest{}, err
	}
	var m Manifest
	if err = json.Unmarshal(data, &m); err != nil {
		return Manifest{}, fmt.Errorf("%w: %w", ErrDamaged, err)
	}
	if m.Result != "ok" && m.Result != "failed" {
		return Manifest{}, fmt.Errorf("%w: result %q", ErrDamaged, m.Result)
	}
	if want, got := normalized(k), normalized(m.Key); want != got {
		return Manifest{}, fmt.Errorf("%w: it names another key", ErrDamaged)
	}
	return m, nil
}

// normalized gives the path of a key, which names all its inputs.
func normalized(k resolver.Key) string {
	p, err := k.Path()
	if err != nil {
		return ""
	}
	return p
}

// ErrNoOutputDigest means an ok manifest records no output size and digest, as
// those an older version wrote do. Its output cannot be checked, so the entry
// is damaged and derived again; the error matches ErrDamaged too.
var ErrNoOutputDigest = errors.New("the manifest records no output digest")

// verified checks that an ok result's output is the file the manifest describes.
// It reads the output once. A failed result has no output. An output that is
// gone, or not the one recorded, is ErrDamaged. An output the filesystem fails
// to open or read, such as EACCES or EIO, is that error, since the entry may be
// fine and only the disk is not.
func (s *Store) verified(k resolver.Key, m Manifest) error {
	if m.Result != "ok" {
		return nil
	}
	if m.OutputSHA256 == "" {
		return fmt.Errorf("%w: %w", ErrDamaged, ErrNoOutputDigest)
	}
	path, err := k.Path()
	if err != nil {
		return err
	}
	f, err := s.root.Open(filepath.Join(path, "output"))
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %w", ErrDamaged, err)
	}
	if err != nil {
		return err
	}
	size, sum, err := measure(f)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if size != m.OutputBytes || sum != m.OutputSHA256 {
		return fmt.Errorf("%w: the output is not the one recorded", ErrDamaged)
	}
	return nil
}

func measure(r io.Reader) (int64, string, error) {
	h := sha256.New()
	n, err := io.Copy(h, r)
	return n, hex.EncodeToString(h.Sum(nil)), err
}

// ReadVerified returns the output of an ok result, having checked the bytes it
// returns against the size and digest the manifest records, so what a caller
// parses is what extract wrote. A manifest with no digest, an output that is
// gone, or one that is not the recorded one is ErrDamaged; a disk that will not
// open or read it is that error, since the entry may be fine.
func (s *Store) ReadVerified(k resolver.Key) ([]byte, error) {
	m, err := s.Lookup(k)
	if err != nil {
		return nil, err
	}
	if m.Result != "ok" {
		return nil, errors.New(m.Reason)
	}
	if m.OutputSHA256 == "" {
		return nil, fmt.Errorf("%w: %w", ErrDamaged, ErrNoOutputDigest)
	}
	path, err := k.Path()
	if err != nil {
		return nil, err
	}
	data, err := s.root.ReadFile(filepath.Join(path, "output"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %w", ErrDamaged, err)
	}
	if err != nil {
		return nil, err
	}
	if sum := sha256.Sum256(data); int64(len(data)) != m.OutputBytes || hex.EncodeToString(sum[:]) != m.OutputSHA256 {
		return nil, fmt.Errorf("%w: the output is not the one recorded", ErrDamaged)
	}
	return data, nil
}

// OpenOutput reads a successful job's derived bytes.
func (s *Store) OpenOutput(k resolver.Key) (*os.File, error) {
	path, err := k.Path()
	if err != nil {
		return nil, err
	}
	m, err := s.Lookup(k)
	if err != nil {
		return nil, err
	}
	if m.Result != "ok" {
		return nil, errors.New(m.Reason)
	}
	return s.root.Open(filepath.Join(path, "output"))
}

func (s *Store) execute(ctx context.Context, j Job, retry bool) (manifest Manifest, err error) {
	lock, err := s.slot()
	if err != nil {
		return Manifest{}, err
	}
	// The slot is released only once every tool the job started is decided, and
	// it is not unlocked under a tool that would not die: that tool still holds
	// the lock it inherited, and must keep the slot taken while it runs. This
	// holds whether or not the run was abandoned and the marker written.
	groups := newToolGroups()
	defer func() { err = errors.Join(err, releaseSlot(lock, groups.settled() != nil)) }()
	env := s.env
	env.lock = lock
	env.groups = groups
	ctx = context.WithValue(ctx, envKey{}, env)
	if m, hit, err := s.cached(j.Key, retry); hit || err != nil {
		return m, err
	}
	path, err := j.Path()
	if err != nil {
		return Manifest{}, err
	}
	if err = s.root.MkdirAll(path, 0700); err != nil {
		return Manifest{}, err
	}
	// This process holds the slot, so a temp file already in the entry is the
	// leftover of a run that died.
	if err = s.sweepTemp(path); err != nil {
		return Manifest{}, err
	}
	tmp := filepath.Join(path, tempPrefix+rand.Text())
	f, err := s.root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return Manifest{}, err
	}
	defer func() { _ = s.root.Remove(tmp) }()
	runErr := runBounded(ctx, j, f, 2*env.bound)

	// A run that returned nil finished, even if the deadline passed as it did.
	// A failure after the deadline is also the deadline's doing.
	if runErr != nil && !errors.Is(runErr, ctx.Err()) {
		runErr = errors.Join(runErr, ctx.Err())
	}
	// A wedged tool and a stop asked for by the caller are not the input's fault,
	// so no result is stored for either: the same job may be asked again.
	if w := groups.settled(); w != nil {
		return Manifest{}, errors.Join(runErr, w, s.writeWedge(w))
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return Manifest{}, errors.Join(runErr, ctx.Err())
	}
	// A refusal is the caller's to hear and nobody's to remember: nothing is
	// published, and the temp file is removed on the way out.
	if IsRefused(runErr) {
		// The entry directory made for the run goes too, when nothing else is in it.
		_ = s.root.Remove(tmp)
		_ = s.root.Remove(path)
		return Manifest{}, runErr
	}
	return s.settle(j, path, tmp, runErr)
}

// tempPrefix starts the name of every file a run writes before it is renamed.
const tempPrefix = ".tmp-"

// sweepTemp removes the temp files a crashed run left in an entry directory.
// The caller holds the heavy slot, so none of them belongs to a live run.
func (s *Store) sweepTemp(path string) error {
	entries, err := fs.ReadDir(s.root.FS(), path)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), tempPrefix) {
			if err = s.root.Remove(filepath.Join(path, e.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

// settle turns a finished run into a published result: the output renamed into
// place with its size and digest, or the failure and its reason.
func (s *Store) settle(j Job, path, tmp string, runErr error) (m Manifest, err error) {
	m = Manifest{Key: j.Key, Result: "ok"}
	if runErr != nil {
		m.Result = "failed"
		m.Reason = runErr.Error()
		m.Retryable = retryable(runErr)
		// An older output would sit beside a failure the manifest does not describe.
		if err = s.root.Remove(filepath.Join(path, "output")); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return Manifest{}, err
		}
	} else {
		if m.OutputBytes, m.OutputSHA256, err = s.measureFile(tmp); err != nil {
			return Manifest{}, err
		}
		if err = s.root.Rename(tmp, filepath.Join(path, "output")); err != nil {
			return Manifest{}, err
		}
		defer func() {
			if err != nil {
				_ = s.root.Remove(filepath.Join(path, "output"))
			}
		}()
	}
	if err = s.publish(path, tmp, m); err != nil {
		return Manifest{}, err
	}
	if errors.Is(runErr, errWorkerExit) {
		return m, runErr
	}
	return m, nil
}

// measureFile reads a file in the cache once for its size and digest.
func (s *Store) measureFile(name string) (int64, string, error) {
	f, err := s.root.Open(name)
	if err != nil {
		return 0, "", err
	}
	n, sum, err := measure(f)
	return n, sum, errors.Join(err, f.Close())
}

// publish writes the manifest by rename, after the output is on disk, and makes
// both durable: each file is synced before its rename and the directory after,
// so a crash leaves the old state or the new one and never an empty manifest.
func (s *Store) publish(path, tmp string, m Manifest) error {
	manifestTmp := tmp + ".json"
	defer func() { _ = s.root.Remove(manifestTmp) }()
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	f, err := s.root.OpenFile(manifestTmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err = s.root.Rename(manifestTmp, filepath.Join(path, "manifest.json")); err != nil {
		return err
	}
	return s.syncDir(path)
}

// syncDir makes renames in a directory durable. A filesystem that cannot sync a
// directory has nothing more to offer, so that is not an error.
func (s *Store) syncDir(path string) error {
	d, err := s.root.Open(path)
	if err != nil {
		return err
	}
	err = d.Sync()
	if errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.ENOTSUP) {
		err = nil
	}
	return errors.Join(err, d.Close())
}

// cached returns a result that can be reused. A missing, damaged or altered
// entry is a miss. A failed result is a miss when the caller asks to retry, and
// when the environment caused it.
func (s *Store) cached(k resolver.Key, retry bool) (Manifest, bool, error) {
	m, err := s.Lookup(k)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, ErrDamaged) {
		return Manifest{}, false, nil
	}
	if err != nil {
		return Manifest{}, false, err
	}
	if m.Result == "failed" && (retry || m.Retryable) {
		return Manifest{}, false, nil
	}
	if err = s.verified(k, m); errors.Is(err, ErrDamaged) {
		return Manifest{}, false, nil
	} else if err != nil {
		return Manifest{}, false, err
	}
	return m, true, nil
}
