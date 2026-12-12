package blackbox

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

// Args are the decoder options the traces rest on. A change to them is a change
// to the decode job's version. The headers file carries the firmware that picks
// the mode table.
var Args = []string{"--unit-rotation", "raw", "--unit-vbat", "V", "--unit-amperage", "A", "--save-headers"}

const banner = "Blackbox flight log decoder"

var buildStamp = regexp.MustCompile(`\(([^)]+)\)`)

// Version names a decoder for the cache key. blackbox_decode has no version
// option; its help banner carries only the time it was built. So the version is
// that time and a digest of the binary, which tells two builds apart even when
// the stamp is the same. It returns the resolved path and the version.
func Version(ctx context.Context, tool string) (path, version string, err error) {
	path, err = exec.LookPath(tool)
	if err != nil {
		return "", "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var out head
	cmd := exec.Command(path, "--help") //nolint:gosec,nolintlint // The machine config names the decoder.
	cmd.Stdout, cmd.Stderr = &out, &out
	// The decoder prints its help and exits non-zero, so only a start failure or
	// a hang is an error.
	if err := jobs.RunTool(ctx, cmd); err != nil && (cmd.ProcessState == nil || ctx.Err() != nil) {
		return "", "", fmt.Errorf("%s did not run: %w", path, err)
	}
	first, _, _ := strings.Cut(string(out.b), "\n")
	if !strings.HasPrefix(first, banner) {
		return "", "", fmt.Errorf("%s is not blackbox_decode (its help starts %q)", path, truncate(first, 60))
	}
	f, err := os.Open(path) //nolint:gosec,nolintlint // The machine config names the decoder.
	if err != nil {
		return "", "", err
	}
	h := sha256.New()
	_, err = io.Copy(h, f)
	if err = errors.Join(err, f.Close()); err != nil {
		return "", "", err
	}
	stamp := "unknown build"
	if m := buildStamp.FindStringSubmatch(first); m != nil {
		stamp = "built " + m[1]
	}
	return path, fmt.Sprintf("%s, sha256:%x", stamp, h.Sum(nil)[:6]), nil
}

// Decode runs the decoder on workDir/log.bbl, a local copy of the log file, and
// returns every log in it as traces. The decoder writes under workDir/out and
// never beside the input.
func Decode(ctx context.Context, tool, workDir string) (traces.File, error) {
	out := filepath.Join(workDir, "out")
	if err := os.MkdirAll(out, 0o700); err != nil {
		return traces.File{}, err
	}
	var log tail
	args := append(slices.Clone(Args), "--output-dir", out, filepath.Join(workDir, "log.bbl"))
	cmd := exec.Command(tool, args...) //nolint:gosec,nolintlint // The machine config names the decoder.
	cmd.Dir = workDir
	cmd.Stdout, cmd.Stderr = &log, &log
	if err := jobs.RunTool(ctx, cmd); err != nil {
		if ctx.Err() != nil {
			return traces.File{}, fmt.Errorf("blackbox_decode stopped: %w", ctx.Err())
		}
		return traces.File{}, fmt.Errorf("blackbox_decode failed: %w: %s", err, log.String())
	}
	logs, err := readOutputs(out)
	if err != nil {
		return traces.File{}, err
	}
	if len(logs) == 0 {
		return traces.File{}, fmt.Errorf("blackbox_decode wrote no logs: %s", log.String())
	}
	return traces.File{Schema: traces.Schema, Kind: traces.KindBlackbox, Logs: logs}, nil
}

var csvName = regexp.MustCompile(`^log\.(\d+)\.csv$`)

func readOutputs(dir string) ([]traces.Log, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var indexes []int
	for _, e := range entries {
		if m := csvName.FindStringSubmatch(e.Name()); m != nil {
			n, err := strconv.Atoi(m[1])
			if err != nil {
				return nil, err
			}
			indexes = append(indexes, n)
		}
	}
	slices.Sort(indexes)
	logs := make([]traces.Log, 0, len(indexes))
	for _, n := range indexes {
		l, err := readLog(dir, n)
		if err != nil {
			return nil, fmt.Errorf("log %d: %w", n, err)
		}
		logs = append(logs, l)
	}
	return logs, nil
}

func readLog(dir string, n int) (log traces.Log, err error) {
	stem := filepath.Join(dir, fmt.Sprintf("log.%02d", n))
	var closers []io.Closer
	defer func() {
		for _, c := range closers {
			err = errors.Join(err, c.Close())
		}
	}()
	open := func(path string, required bool) (io.Reader, error) {
		f, err := os.Open(path) //nolint:gosec,nolintlint // Inside the job's own work directory.
		if errors.Is(err, os.ErrNotExist) && !required {
			return nil, nil //nolint:nilnil // An absent optional file is not an error.
		}
		if err != nil {
			return nil, err
		}
		closers = append(closers, f)
		return f, nil
	}
	d := Decoded{Index: n}
	if d.CSV, err = open(stem+".csv", true); err != nil {
		return traces.Log{}, err
	}
	if d.Headers, err = open(stem+".headers.csv", false); err != nil {
		return traces.Log{}, err
	}
	if d.Events, err = open(stem+".event", false); err != nil {
		return traces.Log{}, err
	}
	return Parse(d)
}

// head keeps the first bytes written to it.
type head struct{ b []byte }

func (h *head) Write(p []byte) (int, error) {
	if room := 4096 - len(h.b); room > 0 {
		h.b = append(h.b, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

// tail keeps the last bytes written to it, for an error message.
type tail struct{ b bytes.Buffer }

const tailMax = 2048

func (t *tail) Write(p []byte) (int, error) {
	t.b.Write(p)
	if over := t.b.Len() - 4*tailMax; over > 0 {
		t.b.Next(over)
	}
	return len(p), nil
}

func (t *tail) String() string {
	s := strings.TrimSpace(t.b.String())
	if len(s) > tailMax {
		s = s[len(s)-tailMax:]
	}
	return strings.Join(strings.Fields(s), " ")
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
