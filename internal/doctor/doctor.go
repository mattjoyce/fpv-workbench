// Package doctor checks every dependency the workbench has on this machine: the
// config, the data root, the Anam daemon and its reader token, the external
// tools with their versions, and the cache (local disk, free space, a wedged
// heavy slot). It is what an agent runs first.
//
// Every probe runs in its own goroutine under a deadline, all at once, so the
// whole run takes about one deadline however many dependencies are down. A
// probe stuck in a syscall on a hung mount is abandoned and reported as not
// answering; its goroutine stays blocked until the mount answers or the process
// exits, which for a one-shot command is soon.
package doctor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/anam"
	"github.com/mattjoyce/fpv-workbench/internal/blackbox"
	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/jobs"
)

// ReportSchema names the doctor report in the CLI contract.
const ReportSchema = "workbench.doctor/1"

// Subject is the record the workbench reads. Matt's other Anam daemons hold
// other subjects, and an anam_url that points at one of them is a wrong config.
const Subject = "matt-fpv"

// Check is the outcome of one probe.
type Check struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
	// Version is a tool's or the daemon's version, when the probe learned it.
	Version string `json:"version,omitempty"`
	// Skipped marks a check that was not run, so its state is unknown. Detail
	// says why.
	Skipped bool `json:"skipped,omitempty"`
}

// Report is the one document doctor writes.
type Report struct {
	Schema  string  `json:"schema"`
	Version string  `json:"version"`
	OK      bool    `json:"ok"`
	Error   string  `json:"error,omitempty"`
	Checks  []Check `json:"checks"`

	code int
}

// ExitCode follows the CLI contract: 0 when every check passed, 2 when the
// config did not load, and 3 when a dependency is missing or not answering.
func (r Report) ExitCode() int { return r.code }

// Options are the caller's bounds.
type Options struct {
	// Version is the workbench version named in the report.
	Version string
	// Deadline bounds each probe. Zero is 5 seconds.
	Deadline time.Duration
	// MinFree is the free space the cache disk needs to pass. Zero is 1 GiB.
	MinFree uint64
}

// probe fills one or more rows. what names it in a "not answering" error.
type probe struct {
	what  string
	names []string
	run   func(ctx context.Context) []Check
}

// Run loads the config at path, with flags over it, and probes every
// dependency. It always returns a report.
func Run(ctx context.Context, path string, flags map[string]string, opt Options) Report {
	if opt.Deadline <= 0 {
		opt.Deadline = 5 * time.Second
	}
	if opt.MinFree == 0 {
		opt.MinFree = 1 << 30
	}
	cfg, err := config.Load(path, flags)
	return report(ctx, path, cfg, err, opt)
}

// cacheRows are the checks the cache probe fills.
var cacheRows = []string{"cache_dir", "cache_space", "heavy_slot"}

// report probes what a loaded config names. A config whose only problem is a
// cache not proved to lie outside the data root (the data root silent, or a
// call that compares them failed) still names Anam and the tools, so those are
// probed too. The error carries no cache path, so the cache rows are skipped:
// their checks write into the cache.
func report(ctx context.Context, path string, cfg config.Config, err error, opt Options) Report {
	r := Report{Schema: ReportSchema, Version: opt.Version}
	r.Checks = append(r.Checks, row("config", path, err))
	var unproven *config.UnprovenCacheError
	var ps []probe
	switch {
	case err == nil:
		ps = probes(cfg.Dependencies(), opt)
		ps = append(ps, probe{"cache", cacheRows, func(context.Context) []Check { return cache(cfg.CacheDir, opt.MinFree) }})
	case errors.As(err, &unproven):
		ps = probes(unproven.Dependencies, opt)
	default:
		r.Error, r.code = err.Error(), 2
		if errors.Is(err, config.ErrNotAnswering) {
			r.code = 3
		}
		return r
	}
	r.Checks = append(r.Checks, runAll(ctx, ps, opt.Deadline)...)
	if unproven != nil {
		for _, name := range cacheRows {
			r.Checks = append(r.Checks, Check{Name: name, Skipped: true, Detail: "unknown, not checked: the cache could not be proved to lie outside the data root"})
		}
	}
	r.OK = true
	for _, c := range r.Checks {
		if !c.OK {
			r.OK, r.code = false, 3
		}
	}
	return r
}

func probes(dep config.Dependencies, opt Options) []probe {
	tool := func(name, path string) probe {
		return probe{name, []string{name}, func(ctx context.Context) []Check { return []Check{toolVersion(ctx, name, path)} }}
	}
	return []probe{
		{"data root", []string{"data_root"}, func(context.Context) []Check { return []Check{dataRoot(dep.DataRoot)} }},
		{"token file", []string{"token_file"}, func(context.Context) []Check { return []Check{tokenFile(dep.TokenFile)} }},
		{"anam", []string{"anam"}, func(ctx context.Context) []Check { return []Check{anamDaemon(ctx, dep, opt.Deadline)} }},
		tool("ffmpeg", dep.FFmpeg),
		tool("ffprobe", dep.FFprobe),
		{"blackbox_decode", []string{"blackbox_decode"}, func(ctx context.Context) []Check { return []Check{decoder(ctx, dep.BlackboxDecode)} }},
	}
}

// grace is how much longer than its deadline a probe is waited for.
const grace = 250 * time.Millisecond

// runAll starts every probe at once and collects the rows in probe order. Each
// result comes back on one channel; nothing else is shared between them.
func runAll(ctx context.Context, ps []probe, d time.Duration) []Check {
	type done struct {
		i      int
		checks []Check
	}
	results := make(chan done, len(ps))
	for i, p := range ps {
		go func() {
			pctx, cancel := context.WithTimeout(ctx, d)
			defer cancel()
			// A probe that heeds its context stops at d and says why itself. The
			// wait is a little longer, so only a call stuck where no context
			// reaches, such as a syscall on a hung mount, is cut off here.
			checks, err := config.Within(p.what, d+grace, func() ([]Check, error) { return p.run(pctx), nil })
			if err != nil {
				checks = make([]Check, len(p.names))
				for j, name := range p.names {
					checks[j] = Check{Name: name, Detail: err.Error()}
				}
			}
			results <- done{i, checks}
		}()
	}
	ordered := make([][]Check, len(ps))
	got := make([]bool, len(ps))
collect:
	for range ps {
		select {
		case d := <-results:
			ordered[d.i], got[d.i] = d.checks, true
		case <-ctx.Done():
			break collect
		}
	}
	var out []Check
	for i, checks := range ordered {
		if !got[i] {
			// A probe that heeds its context has already stopped, and one stuck
			// where no context reaches is left to finish on its own. Either way
			// the caller asked to stop, so its row says so.
			for _, name := range ps[i].names {
				checks = append(checks, Check{Name: name, Detail: ps[i].what + " not checked: " + ctx.Err().Error()})
			}
		}
		out = append(out, checks...)
	}
	return out
}

func row(name, success string, err error) Check {
	if err != nil {
		return Check{Name: name, Detail: err.Error()}
	}
	return Check{Name: name, OK: true, Detail: success}
}

// readDir lists the session folders, the call a dead mount blocks. It is a
// variable so a test can make it hang.
var readDir = os.ReadDir

// dataRoot proves the data root answers by listing its session folders.
func dataRoot(root string) Check {
	info, err := os.Stat(root)
	switch {
	case err != nil:
		return Check{Name: "data_root", Detail: err.Error()}
	case !info.IsDir():
		return Check{Name: "data_root", Detail: root + " is not a directory"}
	}
	entries, err := readDir(filepath.Join(root, "flights"))
	if err != nil {
		return Check{Name: "data_root", Detail: "no flights folder: " + err.Error()}
	}
	n := 0
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			n++
		}
	}
	return Check{Name: "data_root", OK: true, Detail: fmt.Sprintf("%s reachable, %d session folders", root, n)}
}

// tokenFile names the reader token by its path and never reads it.
func tokenFile(path string) Check {
	name := home(path)
	if problem := config.CheckToken(path); problem != "" {
		return Check{Name: "token_file", Detail: name + " " + problem}
	}
	return Check{Name: "token_file", OK: true, Detail: name + " present"}
}

// anamDaemon asks /healthz, then /v1/status with the reader token, and checks
// the daemon holds the workbench's subject. The token file is named by its base
// name and never printed.
func anamDaemon(ctx context.Context, cfg config.Dependencies, d time.Duration) Check {
	const name = "anam"
	c, err := anam.New(cfg.AnamURL, cfg.TokenFile, d)
	if err != nil {
		return Check{Name: name, Detail: err.Error()}
	}
	defer c.Close()
	if err := c.Health(ctx); err != nil {
		return Check{Name: name, Detail: late(ctx, d, err).Error()}
	}
	st, err := c.Status(ctx)
	switch {
	case ctx.Err() != nil:
		return Check{Name: name, Detail: "daemon up, " + late(ctx, d, err).Error()}
	case errors.Is(err, anam.ErrTokenRefused):
		return Check{Name: name, Detail: fmt.Sprintf("daemon up, token refused (%s)", filepath.Base(cfg.TokenFile))}
	case err != nil:
		return Check{Name: name, Detail: "daemon up, " + err.Error()}
	}
	// The answer came back to a call that carried the token, so no text from it
	// is printed unless it is a value the workbench knows: the subject only when
	// it is ours, and then as the constant, never the answer's bytes; the
	// version only in a version's shape, and never when it holds the token or
	// is part of it.
	version := daemonVersion(st.Version)
	if version != "" && c.Echoes(version) {
		version = ""
	}
	subject := st.Subject
	if subject == "" {
		subject = st.Person
	}
	if subject != Subject {
		return Check{Name: name, Version: version, Detail: "daemon up, but its subject is not " + Subject}
	}
	shown := version
	if shown == "" {
		shown = "of an unrecognised version"
	}
	return Check{Name: name, OK: true, Version: version, Detail: fmt.Sprintf("answering, subject %s, W %d, daemon %s", Subject, st.W, shown)}
}

// versionShape is what a daemon version looks like, such as v0.840-1cfaf62:
// a v, a major and minor number, and a short build suffix.
var versionShape = regexp.MustCompile(`^v[0-9]+\.[0-9]+[0-9A-Za-z.+-]{0,20}$`)

// maxVersion bounds a version's length, well under the reader token's 64.
const maxVersion = 32

// daemonVersion is the version the daemon gave, or "" when it does not look
// like one and so may be anything the answer chose to echo.
func daemonVersion(v string) string {
	if len(v) <= maxVersion && versionShape.MatchString(v) {
		return v
	}
	return ""
}

// late says a call ran out of the probe's deadline, rather than the longer
// bound the Anam client names, and otherwise returns err as it is.
func late(ctx context.Context, d time.Duration, err error) error {
	if ctx.Err() == nil {
		return err
	}
	return fmt.Errorf("anam %w after %s", config.ErrNotAnswering, d)
}

// toolVersion runs `<tool> -version`, as ffmpeg and ffprobe take it, and reads
// the version from the first line, "<name> version <v> ...". A tool that names
// itself otherwise, such as ffmpeg set as ffprobe, fails.
func toolVersion(ctx context.Context, name, tool string) Check {
	path, err := exec.LookPath(tool)
	if err != nil {
		return Check{Name: name, Detail: err.Error()}
	}
	var out capped
	cmd := exec.Command(path, "-version") //nolint:gosec,nolintlint // The machine config names the tool.
	cmd.Stdout, cmd.Stderr = &out, io.Discard
	if err := jobs.RunTool(ctx, cmd); err != nil {
		if ctx.Err() != nil {
			return Check{Name: name, Detail: fmt.Sprintf("%s -version %s", home(path), config.ErrNotAnswering)}
		}
		return Check{Name: name, Detail: fmt.Sprintf("%s -version failed: %v", path, err)}
	}
	first, _, _ := strings.Cut(string(out.b), "\n")
	fields := strings.Fields(first)
	if len(fields) < 3 || fields[1] != "version" {
		return Check{Name: name, Detail: fmt.Sprintf("%s does not say its version (its first line is %q)", path, truncate(first, 60))}
	}
	if fields[0] != name {
		return Check{Name: name, Detail: fmt.Sprintf("%s is %s, not %s", path, truncate(fields[0], 30), name)}
	}
	return Check{Name: name, OK: true, Version: fields[2], Detail: fields[2] + " at " + home(path)}
}

// decoder asks blackbox_decode for the version extract keys the cache with.
func decoder(ctx context.Context, tool string) Check {
	path, version, err := blackbox.Version(ctx, tool)
	if err != nil {
		return Check{Name: "blackbox_decode", Detail: err.Error()}
	}
	return Check{Name: "blackbox_decode", OK: true, Version: version, Detail: version + " at " + home(path)}
}

// cache checks the cache in order: on local disk and writable, its free space,
// and the heavy slot. They run in one goroutine, so the slot is read after the
// write check has made the directory. Reading the slot writes nothing.
func cache(dir string, minFree uint64) []Check {
	shown := home(dir)
	local := row("cache_dir", shown+" on local disk, writable", config.CheckCache(dir))
	space := Check{Name: "cache_space"}
	if free, err := freeBytes(dir); err != nil {
		space.Detail = err.Error()
	} else {
		space.OK = free >= minFree
		space.Detail = size(free) + " free"
		if !space.OK {
			space.Detail += ", below " + size(minFree)
		}
	}
	slot := Check{Name: "heavy_slot"}
	s, err := jobs.OpenReader(dir)
	if err != nil {
		slot.Detail = err.Error()
		return []Check{local, space, slot}
	}
	wedged, err := s.Wedged()
	err = errors.Join(err, s.Close())
	switch {
	case err != nil:
		slot.Detail = err.Error()
	case wedged != "":
		slot.Detail = wedged
	default:
		slot.OK, slot.Detail = true, "not wedged"
	}
	return []Check{local, space, slot}
}

// nearest is dir, or its nearest ancestor that exists.
func nearest(dir string) string {
	dir = filepath.Clean(dir)
	for {
		if _, err := os.Stat(dir); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return dir
		}
		dir = parent
	}
}

// size writes a byte count in binary units.
func size(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	value, prefix := float64(n), "KMGTPE"
	i := -1
	for value >= unit && i < len(prefix)-1 {
		value /= unit
		i++
	}
	return fmt.Sprintf("%.1f %ciB", value, prefix[i])
}

// home shows a path under the home directory with ~, as the config writes it.
func home(path string) string {
	dir, err := os.UserHomeDir()
	if err != nil || dir == "" {
		return path
	}
	if rel, err := filepath.Rel(dir, path); err == nil && filepath.IsLocal(rel) {
		return "~/" + filepath.ToSlash(rel)
	}
	return path
}

// capped keeps the first few kilobytes a tool writes and drops the rest, so a
// tool that prints without end cannot fill memory.
type capped struct{ b []byte }

func (c *capped) Write(p []byte) (int, error) {
	const limit = 4 << 10
	if room := limit - len(c.b); room > 0 {
		c.b = append(c.b, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// Write prints the report as one JSON document or as text, one row per check.
func (r Report) Write(w io.Writer, asJSON bool) error {
	if asJSON {
		return json.NewEncoder(w).Encode(r)
	}
	if r.Error != "" {
		if _, err := fmt.Fprintf(w, "error: %s\n", r.Error); err != nil {
			return err
		}
	}
	for _, c := range r.Checks {
		status := "PASS"
		switch {
		case c.Skipped:
			status = "SKIP"
		case !c.OK:
			status = "FAIL"
		}
		if _, err := fmt.Fprintf(w, "%s  %-15s  %s\n", status, c.Name, c.Detail); err != nil {
			return err
		}
	}
	return nil
}
