// Package sha256sidecar maintains stat-validated SHA-256 sidecar records for
// evidence files in a dedicated directory outside the data root.
package sha256sidecar

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/resolver"
	"github.com/mattjoyce/fpv-workbench/internal/session"
)

// Schema is the versioned identifier of one sidecar JSON file.
const Schema = "fpv-workbench.sha256-sidecar/1"

// ReportSchema is the versioned identifier of a session hash report.
const ReportSchema = "fpv-workbench.hash/1"

// Record is one stat-validated SHA-256 sidecar written outside data_root.
type Record struct {
	Schema     string `json:"schema"`
	Path       string `json:"path"`
	SHA256     string `json:"sha256"`
	Size       int64  `json:"size"`
	MTimeNS    int64  `json:"mtime_ns"`
	VerifiedAt string `json:"verified_at"`
}

// FileResult describes the outcome of hashing or verifying one evidence file.
type FileResult struct {
	Path     string `json:"path"`
	SHA256   string `json:"sha256,omitempty"`
	Expected string `json:"expected,omitempty"`
	Size     int64  `json:"size,omitempty"`
	Status   string `json:"status"` // cached | hashed | verified | mismatch | error
	Error    string `json:"error,omitempty"`
}

// Summary tallies a session hashing pass.
type Summary struct {
	Total    int `json:"total"`
	Cached   int `json:"cached"`
	Hashed   int `json:"hashed"`
	Verified int `json:"verified"`
	Mismatch int `json:"mismatch"`
	Errors   int `json:"errors"`
}

// Report is the JSON output of HashSession.
type Report struct {
	Schema    string       `json:"schema"`
	Session   string       `json:"session"`
	SHA256Dir string       `json:"sha256_dir,omitempty"`
	Verify    bool         `json:"verify"`
	Summary   Summary      `json:"summary"`
	Results   []FileResult `json:"results"`
}

// SidecarPath returns the deterministic sidecar path for a validated relative
// evidence path under sidecarDir.
func SidecarPath(sidecarDir, relPath string) (string, error) {
	if strings.TrimSpace(sidecarDir) == "" {
		return "", errors.New("sha256_dir is not configured")
	}
	if !resolver.ValidEvidencePath(relPath) {
		return "", fmt.Errorf("invalid evidence path %q", relPath)
	}
	return filepath.Join(sidecarDir, filepath.FromSlash(relPath)+".sha256.json"), nil
}

// Lookup returns a cached SHA-256 digest when sidecarDir holds a valid record
// whose size and nanosecond mtime match the current evidence file.
// Any missing, unreadable, corrupt, or stale sidecar returns ("", false, nil).
func Lookup(sidecarDir, dataRoot, relPath string) (string, bool, error) {
	if strings.TrimSpace(sidecarDir) == "" || !resolver.ValidEvidencePath(relPath) {
		return "", false, nil
	}
	evPath, err := resolver.Evidence(dataRoot, relPath)
	if err != nil {
		return "", false, nil
	}
	info, err := os.Stat(evPath)
	if err != nil || !info.Mode().IsRegular() {
		return "", false, nil
	}
	rec, ok := readSidecar(sidecarDir, relPath)
	if !ok {
		return "", false, nil
	}
	if rec.Size != info.Size() || rec.MTimeNS != info.ModTime().UnixNano() {
		return "", false, nil
	}
	digest, err := resolver.Digest(rec.SHA256)
	if err != nil {
		return "", false, nil
	}
	return digest, true, nil
}

func readSidecar(sidecarDir, relPath string) (Record, bool) {
	sp, err := SidecarPath(sidecarDir, relPath)
	if err != nil {
		return Record{}, false
	}
	raw, err := os.ReadFile(sp) //nolint:gosec // Path is validated by resolver.ValidEvidencePath under configured sha256_dir.
	if err != nil {
		return Record{}, false
	}
	var rec Record
	if err := json.Unmarshal(raw, &rec); err != nil {
		return Record{}, false
	}
	if rec.Schema != Schema || rec.Path != relPath {
		return Record{}, false
	}
	return rec, true
}

// Write atomically persists a stat-bound SHA-256 sidecar for relPath.
func Write(sidecarDir, dataRoot, relPath, digest string) (Record, error) {
	digest, err := resolver.Digest(digest)
	if err != nil {
		return Record{}, err
	}
	sp, err := SidecarPath(sidecarDir, relPath)
	if err != nil {
		return Record{}, err
	}
	evPath, err := resolver.Evidence(dataRoot, relPath)
	if err != nil {
		return Record{}, err
	}
	info, err := os.Stat(evPath)
	if err != nil {
		return Record{}, err
	}
	rec := Record{
		Schema:     Schema,
		Path:       relPath,
		SHA256:     digest,
		Size:       info.Size(),
		MTimeNS:    info.ModTime().UnixNano(),
		VerifiedAt: time.Now().UTC().Format(time.RFC3339),
	}
	if err := writeRecordAtomic(sp, rec); err != nil {
		return Record{}, err
	}
	return rec, nil
}

func writeRecordAtomic(dst string, rec Record) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	b, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	tmp, err := os.CreateTemp(dir, ".sha256-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// HashFile hashes one evidence file (respecting ctx cancellation) or reuses its
// valid sidecar when verify is false. If expectedDigest is non-empty, a mismatch
// is reported with status "mismatch".
func HashFile(ctx context.Context, sidecarDir, dataRoot, relPath, expectedDigest string, verify bool) FileResult {
	res := FileResult{Path: relPath, Expected: expectedDigest}
	if err := ctx.Err(); err != nil {
		res.Status, res.Error = "error", err.Error()
		return res
	}
	evPath, err := resolver.Evidence(dataRoot, relPath)
	if err != nil {
		res.Status, res.Error = "error", err.Error()
		return res
	}
	info, err := os.Stat(evPath)
	if err != nil {
		res.Status, res.Error = "error", err.Error()
		return res
	}
	res.Size = info.Size()

	if !verify {
		if d, ok, _ := Lookup(sidecarDir, dataRoot, relPath); ok {
			res.SHA256 = d
			if expectedDigest != "" && !strings.EqualFold(d, expectedDigest) {
				res.Status = "mismatch"
				res.Error = fmt.Sprintf("sidecar digest %s does not match declared %s", d, expectedDigest)
				return res
			}
			res.Status = "cached"
			return res
		}
	}

	prior, hasPrior := Record{}, false
	if verify && sidecarDir != "" {
		prior, hasPrior = readSidecar(sidecarDir, relPath)
	}

	digest, err := hashStream(ctx, evPath)
	if err != nil {
		res.Status, res.Error = "error", err.Error()
		return res
	}
	res.SHA256 = digest

	if !checkHashMatch(&res, digest, expectedDigest, verify, hasPrior, prior, info) {
		return res
	}
	if strings.TrimSpace(sidecarDir) != "" {
		if _, err := Write(sidecarDir, dataRoot, relPath, digest); err != nil {
			res.Status, res.Error = "error", fmt.Sprintf("write sidecar: %v", err)
			return res
		}
	}
	res.Status = "hashed"
	if verify {
		res.Status = "verified"
	}
	return res
}

func checkHashMatch(res *FileResult, digest, expected string, verify, hasPrior bool, prior Record, info os.FileInfo) bool {
	if expected != "" && !strings.EqualFold(digest, expected) {
		res.Status = "mismatch"
		res.Error = fmt.Sprintf("file digest %s does not match declared %s", digest, expected)
		return false
	}
	if verify && hasPrior && prior.Size == info.Size() && prior.MTimeNS == info.ModTime().UnixNano() && !strings.EqualFold(prior.SHA256, digest) {
		res.Status = "mismatch"
		res.Expected = prior.SHA256
		res.Error = fmt.Sprintf("file digest %s differs from existing sidecar %s with unchanged size/mtime", digest, prior.SHA256)
		return false
	}
	return true
}

func hashStream(ctx context.Context, path string) (string, error) {
	f, err := os.Open(path) //nolint:gosec // Validated evidence path under data_root.
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	buf := make([]byte, 1<<20)
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, rerr := f.Read(buf)
		if n > 0 {
			_, _ = h.Write(buf[:n])
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			return "", rerr
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// HashSession hashes (or verifies) every evidence file in flights/<sessionName>
// and updates sidecars in cfg.SHA256Dir.
func HashSession(ctx context.Context, cfg config.Config, sessionName string, verify bool) (Report, error) {
	folder, err := session.ReadFolder(cfg.DataRoot, sessionName)
	if err != nil {
		return Report{}, err
	}
	ev := folder.Evidence()
	rep := Report{
		Schema:    ReportSchema,
		Session:   sessionName,
		SHA256Dir: cfg.SHA256Dir,
		Verify:    verify,
		Results:   make([]FileResult, 0, len(ev)),
	}
	for _, item := range ev {
		if err := ctx.Err(); err != nil {
			return rep, err
		}
		r := HashFile(ctx, cfg.SHA256Dir, cfg.DataRoot, item.Path, item.SHA256, verify)
		rep.Results = append(rep.Results, r)
		rep.Summary.Total++
		switch r.Status {
		case "cached":
			rep.Summary.Cached++
		case "hashed":
			rep.Summary.Hashed++
		case "verified":
			rep.Summary.Verified++
		case "mismatch":
			rep.Summary.Mismatch++
		default:
			rep.Summary.Errors++
		}
	}
	return rep, nil
}
