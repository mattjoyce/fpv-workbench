package blackbox

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"maps"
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
	var log output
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
	logs, written, err := readOutputs(out)
	if err != nil {
		return traces.File{}, err
	}
	if err := checkFrames(logs, written, log.frames); err != nil {
		return traces.File{}, err
	}
	if len(logs) == 0 {
		return traces.File{}, fmt.Errorf("blackbox_decode wrote no logs: %s", log.String())
	}
	return traces.File{Schema: traces.Schema, Kind: traces.KindBlackbox, Logs: logs}, nil
}

// checkFrames compares the rows the decoder wrote for each log with the frame
// count it printed for it. The decoder writes one CSV row for every valid main
// frame and counts the same frames in its summary, so the two agree on every log
// of the 12-12 set. The rows written are the ones kept and the ones the parser
// skipped, since a row skipped for a bad cell was still written; comparing the
// kept rows alone would fail a whole file for one bad cell, and fail it again on
// every retry. A short CSV means the decoder could not finish writing, for
// instance on a full disk, since it does not check its writes and still exits
// 0. That is the environment's doing, so the error is transient and nothing is
// stored as ok. A log the decoder printed no count for is kept with a note.
func checkFrames(logs []traces.Log, rows, frames map[int]int) error {
	var short []string
	for i := range logs {
		l := &logs[i]
		want, ok := frames[l.Index]
		switch {
		case !ok && l.Info[UnreadableKey] == "true":
			// The decoder prints a count only for a log it parsed.
		case !ok:
			l.Notes = append(l.Notes, "the decoder printed no frame count for this log, so its rows are not checked")
		case want != rows[l.Index]:
			short = append(short, fmt.Sprintf("log %d has %d rows and the decoder counted %d frames", l.Index, rows[l.Index], want))
		}
	}
	// A log the decoder counted frames for but wrote no CSV for is missing
	// whole, which a walk of the CSVs alone would never see.
	written := make(map[int]bool, len(logs))
	for _, l := range logs {
		written[l.Index] = true
	}
	for _, n := range slices.Sorted(maps.Keys(frames)) {
		if frames[n] > 0 && !written[n] {
			short = append(short, fmt.Sprintf("log %d has no CSV and the decoder counted %d frames", n, frames[n]))
		}
	}
	if len(short) > 0 {
		return jobs.Transient(fmt.Errorf("blackbox_decode output is incomplete (a full disk?): %s", strings.Join(short, "; ")))
	}
	return nil
}

var csvName = regexp.MustCompile(`^log\.(\d+)\.csv$`)

// readOutputs reads every log the decoder wrote, and the rows it wrote for each,
// kept or skipped, by log index.
func readOutputs(dir string) ([]traces.Log, map[int]int, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, err
	}
	var indexes []int
	for _, e := range entries {
		if m := csvName.FindStringSubmatch(e.Name()); m != nil {
			n, err := strconv.Atoi(m[1])
			if err != nil {
				return nil, nil, err
			}
			indexes = append(indexes, n)
		}
	}
	slices.Sort(indexes)
	logs := make([]traces.Log, 0, len(indexes))
	written := make(map[int]int, len(indexes))
	for _, n := range indexes {
		l, rows, err := readLog(dir, n)
		var bad badLog
		if errors.As(err, &bad) {
			// One log the decoder could not read does not cost the others.
			l, rows = unreadable(n, nil, "the log could not be read: "+bad.Error()), 0
		} else if err != nil {
			return nil, nil, fmt.Errorf("log %d: %w", n, err)
		}
		logs = append(logs, l)
		written[n] = rows
	}
	return logs, written, nil
}

func readLog(dir string, n int) (log traces.Log, written int, err error) {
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
		return traces.Log{}, 0, err
	}
	if err = endsInNewline(d.CSV.(*os.File)); err != nil {
		return traces.Log{}, 0, err
	}
	if d.Headers, err = open(stem+".headers.csv", false); err != nil {
		return traces.Log{}, 0, err
	}
	if d.Events, err = open(stem+".event", false); err != nil {
		return traces.Log{}, 0, err
	}
	return parseCounted(d)
}

// endsInNewline refuses a CSV whose last row is cut. The decoder ends every row
// with a newline, so a file that stops anywhere else did not finish.
func endsInNewline(f *os.File) error {
	info, err := f.Stat()
	if err != nil || info.Size() == 0 {
		return err
	}
	var last [1]byte
	if _, err := f.ReadAt(last[:], info.Size()-1); err != nil {
		return err
	}
	if last[0] != '\n' {
		return jobs.Transient(errors.New("a decoded CSV stops in the middle of a row (a full disk?)"))
	}
	return nil
}

// output keeps what the decoder prints, for an error message, and reads its
// per-log summaries as they go by.
type output struct {
	tail
	stats
}

func (o *output) Write(p []byte) (int, error) {
	_, _ = o.tail.Write(p)
	return o.stats.Write(p)
}

var (
	logLine    = regexp.MustCompile(`^Log (\d+) of \d+`)
	framesLine = regexp.MustCompile(`^Frames\s+(\d+)`)
)

// stats reads the summary the decoder prints on stderr after each log it
// decodes: "Log 3 of 20, start ..." and, a few lines on, "Frames 1452 ...". The
// count is of valid I and P frames, which are the rows of the CSV.
type stats struct {
	line   []byte
	log    int
	frames map[int]int
}

func (s *stats) Write(p []byte) (int, error) {
	for _, c := range p {
		if c != '\n' {
			if len(s.line) < 256 {
				s.line = append(s.line, c)
			}
			continue
		}
		s.read(string(s.line))
		s.line = s.line[:0]
	}
	return len(p), nil
}

func (s *stats) read(line string) {
	if m := logLine.FindStringSubmatch(line); m != nil {
		s.log, _ = strconv.Atoi(m[1])
		return
	}
	if m := framesLine.FindStringSubmatch(line); m != nil && s.log > 0 {
		n, err := strconv.Atoi(m[1])
		if err != nil {
			return
		}
		if s.frames == nil {
			s.frames = map[int]int{}
		}
		s.frames[s.log] = n
		s.log = 0
	}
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
