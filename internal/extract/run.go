package extract

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/mattjoyce/fpv-workbench/internal/blackbox"
	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	"github.com/mattjoyce/fpv-workbench/internal/radiolog"
	"github.com/mattjoyce/fpv-workbench/internal/resolver"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
	"github.com/mattjoyce/fpv-workbench/internal/video"
)

// maxRadio bounds a radio log, which is parsed in memory. A real one is tens of
// kilobytes.
const maxRadio = 256 << 20

// staged is a local copy of one evidence file and the sha256 of the bytes that
// were copied. The copy has no name: it is unlinked as soon as it is made, so
// closing it frees it, nothing is left on disk however the process ends, and a
// job that clears the scratch directory cannot take it away. It is read by its
// offset only, so it has no read position to share.
type staged struct {
	f      *os.File
	digest string
	size   int64
	mu     sync.Mutex
	refs   int
}

// Close releases one owner. The final owner frees the unnamed copy.
func (s *staged) Close() error {
	s.mu.Lock()
	s.refs--
	last := s.refs == 0
	s.mu.Unlock()
	if last {
		return s.f.Close()
	}
	return nil
}

func (s *staged) retain() {
	s.mu.Lock()
	s.refs++
	s.mu.Unlock()
}

func (s *staged) reader() io.Reader { return io.NewSectionReader(s.f, 0, s.size) }

// stageFile copies a file of the data root into an unnamed file in dir. On an
// error nothing is left open.
func stageFile(dataRoot, dir, rel string) (*staged, error) {
	return stageSource(dataRoot, dir, rel, openEvidence)
}

// evidenceOpener is the source boundary, permitting a counting reader over a
// real evidence file without replacing staging, hashing, jobs or tools.
type evidenceOpener func(string, string) (io.ReadCloser, error)

func openEvidence(dataRoot, rel string) (io.ReadCloser, error) {
	src, err := resolver.Evidence(dataRoot, rel)
	if err != nil {
		return nil, err
	}
	return os.Open(src) //nolint:gosec,nolintlint // resolver.Evidence confines the path to the data root.
}

func stageSource(dataRoot, dir, rel string, open evidenceOpener) (*staged, error) {
	in, err := open(dataRoot, rel)
	if err != nil {
		return nil, err
	}
	f, err := unnamedFile(dir)
	if err != nil {
		return nil, errors.Join(err, in.Close())
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), in)
	if err = errors.Join(err, in.Close()); err != nil {
		return nil, errors.Join(fmt.Errorf("reading %s: %w", rel, err), f.Close())
	}
	st := &staged{f: f, digest: hex.EncodeToString(h.Sum(nil)), size: n, refs: 1}
	return st, nil
}

// unnamedFile makes a file in dir and unlinks it at once. A decode job clears
// dir before it starts, so the directory can vanish between making it and the
// file, and then it is made again.
func unnamedFile(dir string) (*os.File, error) {
	for attempt := 0; ; attempt++ {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		f, err := os.CreateTemp(dir, "stage-")
		if errors.Is(err, fs.ErrNotExist) && attempt < 3 {
			continue
		}
		if err != nil {
			return nil, err
		}
		if err := os.Remove(f.Name()); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, errors.Join(err, f.Close())
		}
		return f, nil
	}
}

func digestMismatch(rel, got, want string) error {
	return fmt.Errorf("%s has sha256 %s, not the expected %s; evidence is never fixed, so check the file and its SHA256SUMS", rel, got, want)
}

// decode copies the staged log into the job's work directory, checks its
// digest, decodes it there and writes the traces. The decoder never touches the
// data folder, and the digest is checked on the bytes the decoder reads. The
// staged copy is the workbench's own, so a failure to read it is transient.
func (e *extractor) decode(ctx context.Context, rel string, st *staged, out *os.File) (err error) {
	work, err := e.workDir()
	if err != nil {
		return jobs.Transient(err)
	}
	defer func() { err = errors.Join(err, os.RemoveAll(work)) }()
	dst, err := os.OpenFile(filepath.Join(work, "log.bbl"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) //nolint:gosec,nolintlint // Inside the job's own work directory.
	if err != nil {
		return jobs.Transient(err)
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(dst, h), st.reader())
	if err = errors.Join(err, dst.Close()); err != nil {
		return jobs.Transient(fmt.Errorf("copying %s: %w", rel, err))
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != st.digest {
		return jobs.Transient(digestMismatch(rel, got, st.digest))
	}
	file, err := blackbox.Decode(ctx, e.decoder, work)
	if err != nil {
		return err
	}
	return traces.Write(out, file)
}

// measure copies the staged clip into the job's work directory, checks its
// digest, and measures the camera's motion in it there, one frame at a time
// through ffmpeg, which runs under the job's supervision and is killed with it.
// The clip is never read whole into memory. The staged copy is the workbench's
// own, so a failure to read it is transient.
func (e *extractor) measure(ctx context.Context, rel string, st *staged, out *os.File) (err error) {
	work, err := e.workDir()
	if err != nil {
		return jobs.Transient(err)
	}
	defer func() { err = errors.Join(err, os.RemoveAll(work)) }()
	name := filepath.Join(work, "clip"+strings.ToLower(filepath.Ext(rel)))
	if err := copyClip(name, rel, st); err != nil {
		return err
	}
	s, err := video.Measure(ctx, video.Tools{FFmpeg: e.ffmpeg, FFprobe: e.ffprobe}, name)
	if err != nil {
		return err
	}
	return traces.Write(out, s.File())
}

// copyClip checks the bytes handed from the shared local stage to each tool.
func copyClip(name, rel string, st *staged) error {
	dst, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) //nolint:gosec,nolintlint // Inside the job's own work directory.
	if err != nil {
		return jobs.Transient(err)
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(dst, h), st.reader())
	if err = errors.Join(err, dst.Close()); err != nil {
		return jobs.Transient(fmt.Errorf("copying %s: %w", rel, err))
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != st.digest {
		return jobs.Transient(digestMismatch(rel, got, st.digest))
	}
	return nil
}

// parseRadio reads a staged radio log and writes its traces. A radio log is
// parsed in memory, so one over maxRadio is refused.
func parseRadio(rel string, st *staged, out *os.File) error {
	if st.size > maxRadio {
		return fmt.Errorf("%s is larger than %d bytes", rel, maxRadio)
	}
	data, err := io.ReadAll(st.reader())
	if err != nil {
		return jobs.Transient(fmt.Errorf("reading the copy of %s: %w", rel, err))
	}
	log, err := radiolog.Parse(bytes.NewReader(data))
	if err != nil {
		return err
	}
	return traces.Write(out, traces.File{Kind: traces.KindRadio, Logs: []traces.Log{log}})
}

// workDir makes an empty scratch directory on the cache's disk. The job holds
// the heavy slot, so any directory left in tmp by a killed run is garbage.
func (e *extractor) workDir() (string, error) {
	return jobs.Scratch(e.cfg.CacheDir)
}
