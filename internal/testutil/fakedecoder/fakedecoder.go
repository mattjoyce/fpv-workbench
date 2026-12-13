// Package fakedecoder builds a stand-in for blackbox_decode for tests: a shell
// script that prints a banner for --help and writes small synthetic output for a
// decode. Nothing in it comes from a real flight.
//
// macOS checks each new executable the first time it runs, one at a time, which
// under a full parallel test run can take seconds. So New runs each script once
// before it returns, outside any deadline a test measures, and a package whose
// TestMain calls Main shares one script among the tests that ask for the same
// one.
package fakedecoder

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// shared is the directory Main made for scripts that several tests use, and
// the scripts already in it, by content. Main sets dir before any test runs
// and removes it after the last, so the tests only read it.
var shared struct {
	dir   string
	mu    sync.Mutex
	paths map[string]*script
}

// script is one shared script, written and run once.
type script struct {
	once sync.Once
	path string
	err  error
}

// Main runs a package's tests with one directory of decoder scripts that the
// tests share, and removes it after them. Call it from TestMain:
//
//	func TestMain(m *testing.M) { os.Exit(fakedecoder.Main(m)) }
func Main(m *testing.M) int {
	dir, err := os.MkdirTemp("", "fakedecoder-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "fakedecoder:", err)
		return 1
	}
	shared.dir, shared.paths = dir, map[string]*script{}
	code := m.Run()
	if err := os.RemoveAll(dir); err != nil {
		fmt.Fprintln(os.Stderr, "fakedecoder:", err)
	}
	return code
}

// Warm runs an executable once with args and ignores how it exits, so that the
// system's check of a new executable is paid here and not inside a deadline a
// test measures. It waits at most two minutes.
//
// A script just written can be refused with ETXTBSY on Linux: a process
// another test forks at that moment holds a copy of the descriptor it was
// written through until that process execs. So Warm tries again while the
// refusal lasts. Once it has run, no descriptor writes the file, and later
// runs are not refused.
func Warm(path string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	err := exec.CommandContext(ctx, path, args...).Run() //nolint:gosec // a test's own script
	for errors.Is(err, syscall.ETXTBSY) && ctx.Err() == nil {
		time.Sleep(10 * time.Millisecond)
		err = exec.CommandContext(ctx, path, args...).Run() //nolint:gosec // a test's own script
	}
	if ctx.Err() != nil {
		return fmt.Errorf("%s did not start: %w", path, ctx.Err())
	}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return err
	}
	return nil
}

// Columns are the decoder CSV columns the extract job reads, in decoder order.
var Columns = []string{
	"loopIteration", "time (us)", "rcCommand[0]", "rcCommand[1]", "rcCommand[2]", "rcCommand[3]",
	"vbatLatest (V)", "amperageLatest (A)", "rssi", "gyroADC[0]", "gyroADC[1]", "gyroADC[2]",
	"accSmooth[0]", "accSmooth[1]", "accSmooth[2]", "motor[0]", "motor[1]", "motor[2]", "motor[3]",
	"eRPM[0]", "eRPM[1]", "eRPM[2]", "eRPM[3]", "energyCumulative (mAh)", "flightModeFlags (flags)", "rxSignalReceived",
}

// CSV returns a decoded log of n frames 5 ms apart, starting 1 s after power-on.
// frame i carries label(i) in the flight mode flags column.
func CSV(n int, label func(i int) string) string {
	var b strings.Builder
	b.WriteString(strings.Join(Columns, ", ") + "\n")
	for i := range n {
		fmt.Fprintf(&b, "%d, %d, %d, %d, %d, %d, 3.%02d, 0.%02d, 1000, %d, %d, %d, 10, 20, 2048, 158, 159, 160, 161, 5, 6, 7, 8, %d, %s, 1\n",
			i, 1_000_000+5000*i, i%7-3, i%5-2, 0, 1000+i%100, 80-i%20, i%30, i%9-4, 0, i%3, i/10, label(i))
	}
	return b.String()
}

// Headers returns a --save-headers file for a firmware revision line.
func Headers(revision string) string {
	return "fieldname, fieldvalue\n" +
		"Product,\"Blackbox flight data recorder by Nicholas Sherlock\"\n" +
		"Field I name,\"loopIteration,time,rcCommand[0]\"\n" +
		"Firmware type,\"Betaflight\"\n" +
		"Firmware revision,\"" + revision + "\"\n" +
		"Firmware date,\"Jan  1 2026 00:00:00\"\n" +
		"Board information,\"ABCD TESTBOARD\"\n" +
		"Craft name,\"TEST CRAFT\"\n" +
		"acc_1G,\"2048\"\n" +
		"vbatcellvoltage,\"330,360,440\"\n" +
		"vbatref,\"421\"\n"
}

// Options say what the script does on a decode.
type Options struct {
	// Mode is "ok" (default), "fail" (exit 1 with a message), "empty" (exit 0
	// and no files), "signal" (kill itself with SIGKILL, as the OOM killer
	// would), "hang" (write its pid to Marker, if set, and sleep far past any
	// timeout), or "slow" (touch Marker, sleep two seconds, then do what "ok" does).
	Mode string
	// Logs are the decoded logs written as log.01.csv, log.02.csv and so on.
	Logs []Log
	// Marker is a file the "slow" and "hang" modes create when they start decoding.
	Marker string
}

// Log is one decoded log. The script prints the decoder's own summary for it
// on stderr, with a frame count of Frames, or of the CSV's rows when Frames is
// zero. NoSummary leaves the summary out, as the decoder does for a log it could
// not parse. NoFiles writes none of the log's files but still prints its
// summary, as a decoder that could not finish writing would.
type Log struct {
	CSV, Headers, Events string
	Frames               int
	NoSummary            bool
	NoFiles              bool
}

func (l Log) frames() int {
	if l.Frames != 0 {
		return l.Frames
	}
	return max(strings.Count(l.CSV, "\n")-1, 0)
}

// New writes the script, runs it once and returns its path. With Main, a test
// that asks for the same script as another gets the same file.
func New(t *testing.T, o Options) string {
	t.Helper()
	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	b.WriteString("if [ \"$1\" = \"--help\" ]; then\n  echo 'Blackbox flight log decoder by Nicholas Sherlock (Jan  1 2026 00:00:00)'\n  echo\n  echo 'Usage:'\n  exit 255\nfi\n")
	b.WriteString("out=''; prev=''; last=''\nfor a in \"$@\"; do\n  if [ \"$prev\" = '--output-dir' ]; then out=\"$a\"; fi\n  prev=\"$a\"; last=\"$a\"\ndone\n")
	b.WriteString("[ -f \"$last\" ] || { echo \"no input $last\" >&2; exit 3; }\n")
	b.WriteString("[ \"$out\" != \"$(dirname \"$last\")\" ] || { echo 'would write beside the input' >&2; exit 4; }\n")
	switch o.Mode {
	case "fail":
		b.WriteString("echo 'Failed to parse the log: boom' >&2\nexit 1\n")
	case "empty":
		b.WriteString("echo 'Data file contained no logs'\nexit 0\n")
	case "signal":
		b.WriteString("kill -KILL $$\n")
	case "hang":
		if o.Marker != "" {
			fmt.Fprintf(&b, "echo $$ > '%s'\n", o.Marker)
		}
		b.WriteString("sleep 600\n")
	default:
		if o.Mode == "slow" {
			fmt.Fprintf(&b, "touch '%s'\nsleep 2\n", o.Marker)
		}
		for i, l := range o.Logs {
			if l.NoFiles {
				continue
			}
			stem := fmt.Sprintf("log.%02d", i+1)
			// printf, not a here document, so a CSV without a final newline stays cut.
			fmt.Fprintf(&b, "printf '%%s' '%s' > \"$out/%s.csv\"\n", strings.ReplaceAll(l.CSV, "'", `'\''`), stem)
			if l.Headers != "" {
				fmt.Fprintf(&b, "cat > \"$out/%s.headers.csv\" <<'WBEOF'\n%sWBEOF\n", stem, l.Headers)
			}
			if l.Events != "" {
				fmt.Fprintf(&b, "cat > \"$out/%s.event\" <<'WBEOF'\n%sWBEOF\n", stem, l.Events)
			}
		}
		for i, l := range o.Logs {
			if l.NoSummary {
				continue
			}
			fmt.Fprintf(&b, "echo 'Log %d of %d, start 00:01.000, end 00:02.000, duration 00:01.000' >&2\n", i+1, len(o.Logs))
			fmt.Fprintf(&b, "echo 'Statistics' >&2\necho 'I frames     %d   69.0 bytes avg    14360 bytes total' >&2\n", l.frames())
			fmt.Fprintf(&b, "echo 'Frames %9d   41.6 bytes avg    60368 bytes total' >&2\n", l.frames())
		}
		b.WriteString("echo 'Decoded'\n")
	}
	path, err := place(t, b.String())
	if err != nil {
		t.Fatal(err)
	}
	return path
}

// place writes a script and runs it once with --help, which every mode answers
// at once. With Main, a script of the same content is written once and shared.
func place(t *testing.T, body string) (string, error) {
	if shared.dir == "" {
		path := filepath.Join(t.TempDir(), "blackbox_decode")
		return path, write(path, body)
	}
	sum := sha256.Sum256([]byte(body))
	key := hex.EncodeToString(sum[:8])
	shared.mu.Lock()
	sc := shared.paths[key]
	if sc == nil {
		sc = &script{path: filepath.Join(shared.dir, key, "blackbox_decode")}
		shared.paths[key] = sc
	}
	shared.mu.Unlock()
	sc.once.Do(func() {
		if sc.err = os.Mkdir(filepath.Dir(sc.path), 0o700); sc.err == nil {
			sc.err = write(sc.path, body)
		}
	})
	return sc.path, sc.err
}

func write(path, body string) error {
	if err := os.WriteFile(path, []byte(body), 0o700); err != nil { //nolint:gosec,nolintlint // A test script must be executable.
		return err
	}
	return Warm(path, "--help")
}
