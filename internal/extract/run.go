package extract

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/mattjoyce/fpv-workbench/internal/blackbox"
	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	"github.com/mattjoyce/fpv-workbench/internal/radiolog"
	"github.com/mattjoyce/fpv-workbench/internal/resolver"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

// maxRadioLog bounds a radio log read into memory.
const maxRadioLog = 256 << 20

// openEvidence opens a file below the data root. A read error is marked
// transient, since the share may answer on the next try.
func (e *extractor) openEvidence(rel string) (*os.File, error) {
	src, err := resolver.Evidence(e.cfg.DataRoot, rel)
	if err != nil {
		return nil, jobs.Transient(err)
	}
	f, err := os.Open(src) //nolint:gosec,nolintlint // resolver.Evidence keeps it inside the data root.
	if err != nil {
		return nil, jobs.Transient(err)
	}
	return f, nil
}

func digestMismatch(rel, got, want string) error {
	return fmt.Errorf("%s has sha256 %s, not the expected %s; evidence is never fixed, so check the file and its SHA256SUMS", rel, got, want)
}

// decode copies the log to local disk, checks its digest, decodes it there and
// writes the traces. The copy matters twice: the decoder never touches the data
// folder, and the digest is checked on the bytes the decoder reads.
func (e *extractor) decode(ctx context.Context, rel, digest string, out *os.File) (err error) {
	work, err := e.workDir()
	if err != nil {
		return jobs.Transient(err)
	}
	defer func() { err = errors.Join(err, os.RemoveAll(work)) }()
	src, err := e.openEvidence(rel)
	if err != nil {
		return err
	}
	copyPath := filepath.Join(work, "log.bbl")
	dst, err := os.OpenFile(copyPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) //nolint:gosec,nolintlint // Inside the job's own work directory.
	if err != nil {
		return errors.Join(jobs.Transient(err), src.Close())
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(dst, h), src)
	if err = errors.Join(err, src.Close(), dst.Close()); err != nil {
		return jobs.Transient(fmt.Errorf("copying %s: %w", rel, err))
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != digest {
		return digestMismatch(rel, got, digest)
	}
	file, err := blackbox.Decode(ctx, e.decoder, work)
	if err != nil {
		return err
	}
	return traces.Write(out, file)
}

// parseRadio reads a radio log and writes its traces.
func (e *extractor) parseRadio(rel, digest string, out *os.File) error {
	src, err := e.openEvidence(rel)
	if err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(src, maxRadioLog+1))
	if err = errors.Join(err, src.Close()); err != nil {
		return jobs.Transient(fmt.Errorf("reading %s: %w", rel, err))
	}
	if len(data) > maxRadioLog {
		return fmt.Errorf("%s is larger than %d bytes", rel, maxRadioLog)
	}
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != digest {
		return digestMismatch(rel, hex.EncodeToString(sum[:]), digest)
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
	tmp := filepath.Join(e.cfg.CacheDir, "tmp")
	if err := os.RemoveAll(tmp); err != nil {
		return "", err
	}
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		return "", err
	}
	return os.MkdirTemp(tmp, "decode-")
}
