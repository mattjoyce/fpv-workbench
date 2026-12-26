// Package extract turns a session's blackbox and radio logs into typed traces in
// the cache. Jobs run one at a time through the supervised queue. A clip
// shares one staged copy between camera-motion and picture-stats. It reads only
// the session folder, so it runs with Anam down.
package extract

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/blackbox"
	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	"github.com/mattjoyce/fpv-workbench/internal/picture"
	"github.com/mattjoyce/fpv-workbench/internal/resolver"
	"github.com/mattjoyce/fpv-workbench/internal/session"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
	"github.com/mattjoyce/fpv-workbench/internal/video"
)

// ReportSchema names the extract report in the CLI contract.
const ReportSchema = "workbench.extract/1"

// The job names are part of the cache path. A job's version changes when its
// output could change: the decoder arguments, the trace columns or format, the
// mode tables (through their revision), or the way a file is read.
const (
	DecodeJob = "blackbox-decode"
	RadioJob  = "radio-parse"
	radioVer  = "3"
	// MotionJob measures a clip's camera motion, a sample for each pair of frames.
	MotionJob = "camera-motion"
	// PictureJob measures raw picture values at the full frame rate.
	PictureJob = "picture-stats"
	// AudioJob measures a Zoom recording's spectrum, once, as a value the fit of
	// align reads (rung 7.1). Its output is a spectrum file, not traces.
	AudioJob = "audio-spectrum"
	// KindAudio is the kind of a WAV under an audio folder. It is extract's own:
	// its output is `workbench.spectrum/1`, not a trace file.
	KindAudio = "audio"
)

// cacheKey names the cache entry of a file's traces. Both extract and the
// commands that read its output build the key here, so they cannot disagree.
// The tool version is the decoder's for a blackbox log and ffmpeg's for a clip,
// and no radio log has one.
func cacheKey(kind, digest, toolVersion string) resolver.Key {
	switch kind {
	case traces.KindRadio:
		return KeyFor(RadioJob, digest, "")
	case traces.KindPicture:
		return resolver.Key{Source: digest, Job: PictureJob, Version: picture.Version, Tools: map[string]string{"ffmpeg": toolVersion}}
	case traces.KindVideo:
		return resolver.Key{Source: digest, Job: MotionJob, Version: video.EstimatorVersion, Tools: map[string]string{"ffmpeg": toolVersion}}
	}
	return KeyFor(DecodeJob, digest, toolVersion)
}

// TraceKey is the cache key of the traces of a file of the given kind
// (traces.KindBlackbox, traces.KindRadio, traces.KindVideo or traces.KindPicture),
// made from the
// digest of its bytes and, for a blackbox log or a clip, the version of the
// tool that reads it. Traces.Read builds its key the same way. A reader that
// holds its own store, as serve does, names an entry by kind with it and not
// by job.
func TraceKey(kind, digest, toolVersion string) resolver.Key {
	return cacheKey(kind, digest, toolVersion)
}

// decodeVersion is the decode job's version. 6 keeps the log header's throttle
// curve in each log's info (card 3.1b), so the caches made before it are derived
// again.
func decodeVersion() string { return fmt.Sprintf("6-m%d", blackbox.ModeTableRevision) }

// audioVersion is the audio job's version. It changes with the transform's shape
// (the spectrum package's constants) or with how a recording is read.
const audioVersion = "1"

// AudioKey is the cache key of a recording's spectrum: the sha256 of its bytes,
// the job and its version. No tool is named, since the workbench reads the file
// itself, so a reader of the cache starts no tool to find it.
func AudioKey(digest string) resolver.Key {
	return resolver.Key{Source: digest, Job: AudioJob, Version: audioVersion}
}

// Statuses of one result.
const (
	StatusOK      = "ok"
	StatusFailed  = "failed"
	StatusSkipped = "skipped"
)

// Report is the one JSON document the command writes to stdout.
type Report struct {
	Schema   string            `json:"schema"`
	Version  string            `json:"version"`
	Session  string            `json:"session"`
	OK       bool              `json:"ok"`
	Error    string            `json:"error,omitempty"`
	CacheDir string            `json:"cache_dir,omitempty"`
	Tools    map[string]string `json:"tool_versions,omitempty"`
	Results  []Result          `json:"results"`
	Summary  Summary           `json:"summary"`

	code int
}

// ExitCode follows the CLI contract: 0 when every job is ok, 1 when some jobs
// failed in a valid report, 2 for usage or config, and 3 when a dependency is not
// answering. A dependency problem wins over a failed job.
func (r Report) ExitCode() int { return r.code }

// Summary counts the results.
type Summary struct {
	OK      int `json:"ok"`
	Failed  int `json:"failed"`
	Skipped int `json:"skipped"`
	Cached  int `json:"cached"`
}

// Result is the outcome of one job on one file.
type Result struct {
	Job          string       `json:"job"`
	File         string       `json:"file"`
	SHA256       string       `json:"sha256"` // of the bytes read, checked against SHA256SUMS
	Declared     bool         `json:"digest_declared"`
	Status       string       `json:"status"`
	Cached       bool         `json:"cached"`
	Reason       string       `json:"reason,omitempty"`
	RetryMayHelp bool         `json:"retry_may_help,omitempty"`
	Entry        string       `json:"cache_entry,omitempty"`
	Logs         []LogSummary `json:"logs,omitempty"`
	// Audio is a recording's spectrum, as its header describes it.
	Audio    *AudioSummary `json:"audio,omitempty"`
	Warnings []string      `json:"warnings,omitempty"`
}

// LogSummary describes one log in a result. A blackbox log has frames and a
// radio log has rows.
type LogSummary struct {
	Index       int      `json:"index"`
	Frames      int      `json:"frames,omitempty"`
	Rows        int      `json:"rows,omitempty"`
	DurationS   float64  `json:"duration_s"`
	Firmware    string   `json:"firmware,omitempty"`
	FlightModes []string `json:"flight_modes"`
	CleanEnd    *bool    `json:"clean_end,omitempty"`
	// Unreadable is set on a log with no rows because the decoder wrote nothing
	// usable for it, such as a log whose header was cut. The warnings say why. The
	// other logs of the file are kept.
	Unreadable bool `json:"unreadable,omitempty"`
}

// Options are the caller's choices.
type Options struct {
	// Retry runs again the jobs whose failure is cached.
	Retry bool
	// Version is the workbench version named in the report.
	Version string
	// Log receives progress lines. Nil discards them.
	Log *slog.Logger
	// Deadline bounds the data root probe and the folder read. Zero is 30 seconds.
	Deadline time.Duration
	// WithoutVideo leaves the clips out, for a caller that wants the logs only.
	WithoutVideo bool
	// WithoutAudio leaves the recordings out.
	WithoutAudio bool
}

type target struct {
	ev   session.Evidence
	kind string // traces.KindBlackbox, traces.KindRadio or traces.KindVideo
}

// plan picks the files extract reads, in path order. A log is a .bbl or .bfl
// anywhere under evidence, a radio log is a .csv under a RadioLogs folder, and a
// clip is a .mov, .mp4 or .mkv under a video folder, and a recording is a .wav
// under an audio folder.
func plan(folder session.Folder, opt Options) []target {
	var out []target
	for _, ev := range folder.Evidence() {
		kind, ok := Kind(ev)
		if !ok || (opt.WithoutVideo && kind == traces.KindVideo) || (opt.WithoutAudio && kind == KindAudio) {
			continue
		}
		out = append(out, target{ev, kind})
	}
	return out
}

// Kind says what extract makes of an evidence file: traces.KindBlackbox for a
// .bbl or .bfl, traces.KindRadio for a .csv under a RadioLogs folder,
// traces.KindVideo for a .mov, .mp4 or .mkv under a video folder, KindAudio for
// a .wav under an audio folder, and false for anything else.
func Kind(ev session.Evidence) (string, bool) {
	switch JobFor(ev.Path) {
	case DecodeJob:
		return traces.KindBlackbox, true
	case RadioJob:
		return traces.KindRadio, true
	case AudioJob:
		return KindAudio, true
	}
	if ext := strings.ToLower(path.Ext(ev.Path)); (ext == ".mov" || ext == ".mp4" || ext == ".mkv") && inFolder(ev.Path, "video") {
		return traces.KindVideo, true
	}
	return "", false
}

// JobFor names the job extract runs on an evidence path, or "" for a file it
// leaves alone. A blackbox log is a .bbl or .bfl anywhere under evidence, and a
// radio log is a .csv under a RadioLogs folder, and a recording is a .wav under
// an audio folder.
func JobFor(evidencePath string) string {
	switch ext := strings.ToLower(path.Ext(evidencePath)); {
	case ext == ".bbl" || ext == ".bfl":
		return DecodeJob
	case ext == ".csv" && inFolder(evidencePath, "RadioLogs"):
		return RadioJob
	case ext == ".wav" && inFolder(evidencePath, "audio"):
		return AudioJob
	}
	return ""
}

// KeyFor is the cache key of a job on a file: the sha256 of the file's bytes,
// the job and its version and, for a decode, the decoder's version as
// blackbox.Version gives it. A reader of the cache, such as status, finds a
// result with it and starts nothing.
func KeyFor(job, digest, decoderVersion string) resolver.Key {
	switch job {
	case RadioJob:
		return resolver.Key{Source: digest, Job: RadioJob, Version: radioVer}
	case AudioJob:
		return AudioKey(digest)
	}
	return resolver.Key{Source: digest, Job: DecodeJob, Version: decodeVersion(), Tools: map[string]string{"blackbox_decode": decoderVersion}}
}

func inFolder(p, name string) bool {
	for _, part := range strings.Split(path.Dir(p), "/") {
		if strings.EqualFold(part, name) {
			return true
		}
	}
	return false
}

// SessionName accepts a folder name, "session:<name>" or "flights/<name>".
func SessionName(arg string) string {
	arg = strings.TrimSuffix(strings.TrimPrefix(arg, "session:"), "/")
	return strings.TrimPrefix(arg, "flights/")
}

// Run extracts every blackbox and radio log of the session. It always returns a
// report. A problem that stops the whole run is in Error and in the exit code.
func Run(ctx context.Context, cfg config.Config, name string, opt Options) Report {
	r := Report{Schema: ReportSchema, Version: opt.Version, Session: SessionName(name), CacheDir: cfg.CacheDir, Results: []Result{}}
	if opt.Log == nil {
		opt.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if opt.Deadline <= 0 {
		opt.Deadline = 30 * time.Second
	}
	folder, code, err := ReadFolder(cfg.DataRoot, r.Session, opt.Deadline)
	if err != nil {
		r.Error, r.code = err.Error(), code
		return r
	}
	store, err := jobs.Open(cfg.CacheDir)
	if err != nil {
		r.Error, r.code = err.Error(), 3
		return r
	}
	defer func() { _ = store.Close() }()
	q, err := jobs.NewQueue(store, jobs.Policy{Timeout: cfg.JobTimeout, Restarts: cfg.WorkerRestarts, Window: cfg.WorkerRestartWindow})
	if err != nil {
		r.Error, r.code = err.Error(), 2
		return r
	}
	defer q.Close()
	e := &extractor{cfg: cfg, store: store, queue: q, opt: opt, log: opt.Log}
	targets := plan(folder, opt)
	e.prepareTools(ctx, targets, &r)
	for _, t := range targets {
		if ctx.Err() != nil {
			r.Error, r.code = "interrupted before the last file was read", 3
			break
		}
		r.Results = append(r.Results, e.one(ctx, t)...)
	}
	r.finish()
	return r
}

func (r *Report) finish() {
	for _, res := range r.Results {
		switch res.Status {
		case StatusOK:
			r.Summary.OK++
		case StatusFailed:
			r.Summary.Failed++
		default:
			r.Summary.Skipped++
		}
		if res.Cached {
			r.Summary.Cached++
		}
	}
	r.OK = r.Error == "" && r.Summary.Failed == 0 && r.Summary.Skipped == 0
	switch {
	case r.code != 0: // set when the run stopped early
	case r.Summary.Skipped > 0:
		r.code = 3
	case r.Summary.Failed > 0:
		r.code = 1
	}
}

// ReadFolder reads the session folder, bounded by a deadline because a hung
// mount blocks a call that no context reaches. An unreachable data root is a
// dependency problem, as is a folder the filesystem failed to read, and a
// missing or invalid session is a usage problem.
func ReadFolder(dataRoot, name string, deadline time.Duration) (session.Folder, int, error) {
	type outcome struct {
		f    session.Folder
		code int
		err  error
	}
	done := make(chan outcome, 1)
	go func() {
		if _, err := os.Stat(dataRoot); err != nil {
			done <- outcome{err: fmt.Errorf("data root: %w", err), code: 3}
			return
		}
		f, err := session.ReadFolder(dataRoot, name)
		code := 2
		if errors.Is(err, session.ErrUnreadable) {
			code = 3
		}
		done <- outcome{f: f, err: err, code: code}
	}()
	timer := time.NewTimer(deadline)
	defer timer.Stop()
	select {
	case o := <-done:
		return o.f, o.code, o.err
	case <-timer.C:
		return session.Folder{}, 3, fmt.Errorf("data root %w after %s", config.ErrNotAnswering, deadline)
	}
}

type extractor struct {
	cfg   config.Config
	store *jobs.Store
	queue *jobs.Queue
	opt   Options
	log   *slog.Logger

	decoder        string // resolved path
	decoderVersion string
	decoderErr     error
	// ffmpeg and ffprobe are the resolved paths of the tools a clip is measured
	// with, ffmpegVersion the one that names the cache entries, and videoErr why
	// they cannot be used.
	ffmpeg, ffprobe, ffmpegVersion string
	videoErr                       error
	// blocked is why no further job can run, once the queue has refused one.
	blocked    *blockedJobs
	openSource evidenceOpener
}

type blockedJobs struct {
	reason string
	retry  bool
}

// prepareTools resolves the decoder once, and only when a blackbox log is there,
// and ffmpeg and ffprobe, only when a clip is.
func (e *extractor) prepareTools(ctx context.Context, targets []target, r *Report) {
	var haveBlackbox, haveVideo bool
	for _, t := range targets {
		haveBlackbox = haveBlackbox || t.kind == traces.KindBlackbox
		haveVideo = haveVideo || t.kind == traces.KindVideo
	}
	if haveBlackbox {
		e.decoder, e.decoderVersion, e.decoderErr = blackbox.Version(ctx, e.cfg.BlackboxDecode)
		if e.decoderErr == nil {
			r.addTool("blackbox_decode", e.decoderVersion)
			e.log.Info("decoder", "path", e.decoder, "version", e.decoderVersion)
		}
	}
	if haveVideo {
		e.ffmpeg, e.ffmpegVersion, e.videoErr = video.Version(ctx, e.cfg.FFmpeg)
		if e.videoErr == nil {
			if e.ffprobe, e.videoErr = exec.LookPath(e.cfg.FFprobe); e.videoErr != nil {
				e.videoErr = fmt.Errorf("ffprobe: %w", e.videoErr)
			}
		}
		if e.videoErr == nil {
			r.addTool("ffmpeg", e.ffmpegVersion)
			e.log.Info("ffmpeg", "path", e.ffmpeg, "version", e.ffmpegVersion)
		}
	}
}

func (r *Report) addTool(name, version string) {
	if r.Tools == nil {
		r.Tools = map[string]string{}
	}
	r.Tools[name] = version
}

func (e *extractor) one(ctx context.Context, t target) []Result {
	if t.kind == KindAudio {
		return []Result{e.oneAudio(ctx, t)}
	}
	res := Result{File: t.ev.Path, Declared: t.ev.SHA256 != "", Job: RadioJob}
	switch t.kind {
	case traces.KindBlackbox:
		res.Job = DecodeJob
	case traces.KindVideo:
		res.Job = MotionJob
	}
	if e.blocked != nil {
		return targetResults(t, skipped(res, e.blocked.reason, e.blocked.retry))
	}
	if t.kind == traces.KindBlackbox && e.decoderErr != nil {
		return targetResults(t, skipped(res, "blackbox_decode is not available: "+e.decoderErr.Error(), true))
	}
	if t.kind == traces.KindVideo && e.videoErr != nil {
		return targetResults(t, skipped(res, "ffmpeg is not available: "+e.videoErr.Error(), true))
	}
	// The key is the digest of the bytes on disk, never the declared one. A file
	// that differs from its manifest is refused, and evidence is never fixed.
	st, err := e.stage(ctx, t.ev.Path)
	if err != nil {
		if errors.Is(err, config.ErrNotAnswering) || errors.Is(err, context.Canceled) {
			return targetResults(t, e.refused(res, err))
		}
		res.Status, res.Reason, res.RetryMayHelp = StatusFailed, err.Error(), true
		return targetResults(t, res)
	}
	res.SHA256 = st.digest
	if declared := t.ev.SHA256; declared != "" && declared != st.digest {
		_ = st.Close() // an unlinked copy; closing frees it, and nothing was written
		res.Status, res.Reason = StatusFailed, digestMismatch(t.ev.Path, st.digest, declared).Error()
		return targetResults(t, res)
	}
	defer func() { _ = st.Close() }()
	out := []Result{e.runStaged(ctx, t, st, res)}
	if t.kind == traces.KindVideo {
		t.kind, res.Job = traces.KindPicture, PictureJob
		out = append(out, e.runStaged(ctx, t, st, res))
	}
	return out
}

func targetResults(t target, res Result) []Result {
	out := []Result{res}
	if t.kind == traces.KindVideo {
		res.Job = PictureJob
		out = append(out, res)
	}
	return out
}

func (e *extractor) runStaged(ctx context.Context, t target, st *staged, res Result) Result {
	if e.blocked != nil {
		return skipped(res, e.blocked.reason, e.blocked.retry)
	}
	job, ran := e.job(t, st)
	st.retain()
	job.Release = func() { _ = st.Close() }
	start := time.Now()
	m, err := e.queue.Do(ctx, job, e.opt.Retry)
	if err != nil {
		return e.refused(res, err)
	}
	res.Cached = !ran.Load()
	res.Entry = entryPath(job.Key)
	if m.Result != StatusOK {
		res.Status, res.Reason, res.RetryMayHelp = StatusFailed, m.Reason, m.Retryable
		e.log.Warn("failed", "file", t.ev.Path, "cached", res.Cached, "reason", m.Reason)
		return res
	}
	res.Status = StatusOK
	if err := e.summarize(&res, job.Key); err != nil {
		res.Status, res.Reason, res.RetryMayHelp = StatusFailed, "cached output unreadable: "+err.Error(), true
		return res
	}
	e.log.Info("ok", "file", t.ev.Path, "cached", res.Cached, "took", time.Since(start).Round(time.Millisecond))
	return res
}

func skipped(res Result, reason string, retry bool) Result {
	res.Status, res.Reason, res.RetryMayHelp = StatusSkipped, reason, retry
	return res
}

// refused maps a queue error. A busy slot, a wedged slot and a down worker stop
// the rest of the run too, since every later job would meet the same.
func (e *extractor) refused(res Result, err error) Result {
	switch {
	case errors.Is(err, context.Canceled):
		return skipped(res, "interrupted", true)
	case errors.Is(err, config.ErrNotAnswering):
		e.blocked = &blockedJobs{err.Error(), true}
	case errors.Is(err, jobs.ErrBusy):
		e.blocked = &blockedJobs{"another job holds the heavy slot: " + err.Error(), true}
	case errors.Is(err, jobs.ErrWedged):
		e.blocked = &blockedJobs{err.Error() + "; it clears itself once that process group is gone", false}
	case errors.Is(err, jobs.ErrDown):
		e.blocked = &blockedJobs{err.Error(), false}
	default:
		res.Status, res.Reason, res.RetryMayHelp = StatusFailed, err.Error(), true
		return res
	}
	return skipped(res, e.blocked.reason, e.blocked.retry)
}

func entryPath(k resolver.Key) string {
	p, err := k.Path()
	if err != nil {
		return ""
	}
	return filepath.ToSlash(p)
}

// job builds the supervised job for one file. The flag it returns is set when
// the job really runs, and stays clear when the result came from the cache.
func (e *extractor) job(t target, st *staged) (jobs.Job, *atomic.Bool) {
	ran := &atomic.Bool{}
	tool := e.decoderVersion
	if t.kind == traces.KindVideo || t.kind == traces.KindPicture {
		tool = e.ffmpegVersion
	}
	key := cacheKey(t.kind, st.digest, tool)
	switch t.kind {
	case traces.KindRadio:
		return jobs.Job{Key: key, Run: func(_ context.Context, out *os.File) error {
			ran.Store(true)
			return parseRadio(t.ev.Path, st, out)
		}}, ran
	case traces.KindPicture:
		return jobs.Job{Key: key, Run: func(ctx context.Context, out *os.File) error {
			ran.Store(true)
			return e.measurePicture(ctx, t.ev.Path, st, out)
		}}, ran
	case traces.KindVideo:
		return jobs.Job{Key: key, Run: func(ctx context.Context, out *os.File) error {
			ran.Store(true)
			return e.measure(ctx, t.ev.Path, st, out)
		}}, ran
	}
	return jobs.Job{Key: key, Run: func(ctx context.Context, out *os.File) error {
		ran.Store(true)
		return e.decode(ctx, t.ev.Path, st, out)
	}}, ran
}

// stage copies a file of the data root to the cache's disk, hashing it on the
// way, so the share is read once, the copy is what a job reads, and memory stays
// flat whatever the file's size. A cache hit costs the copy and no more.
func (e *extractor) stage(ctx context.Context, rel string) (*staged, error) {
	return bounded(ctx, e.cfg.JobTimeout, rel, func() (*staged, error) {
		open := e.openSource
		if open == nil {
			open = openEvidence
		}
		return stageSource(e.cfg.DataRoot, filepath.Join(e.cfg.CacheDir, "tmp"), rel, open)
	}, func(st *staged) { _ = st.Close() })
}

// bounded runs read in a goroutine and returns what it returns, or gives up
// when the context ends or the timeout passes. A hung mount blocks a read that
// no context reaches, so a read that does not answer is abandoned rather than
// waited for. If an abandoned read does finish, release, when set, frees what it
// returned, since nobody else will.
func bounded[T any](ctx context.Context, timeout time.Duration, rel string, read func() (T, error), release func(T)) (T, error) {
	type outcome struct {
		v   T
		err error
	}
	done := make(chan outcome, 1)
	go func() { v, err := read(); done <- outcome{v, err} }()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	var err error
	select {
	case o := <-done:
		return o.v, o.err
	case <-ctx.Done():
		err = ctx.Err()
	case <-timer.C:
		err = fmt.Errorf("reading %s: data root %w after %s", rel, config.ErrNotAnswering, timeout)
	}
	if release != nil {
		go func() {
			if o := <-done; o.err == nil {
				release(o.v)
			}
		}()
	}
	var zero T
	return zero, err
}

// hashFile returns the sha256 of a file in the data root. It hashes the bytes as
// they stream past and keeps none of them.
func hashFile(dataRoot, rel string) (string, error) {
	src, err := resolver.Evidence(dataRoot, rel)
	if err != nil {
		return "", err
	}
	f, err := os.Open(src) //nolint:gosec,nolintlint // resolver.Evidence keeps it inside the data root.
	if err != nil {
		return "", err
	}
	h := sha256.New()
	_, err = io.Copy(h, f)
	if err = errors.Join(err, f.Close()); err != nil {
		return "", fmt.Errorf("reading %s: %w", rel, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (e *extractor) summarize(res *Result, key resolver.Key) error {
	f, err := e.store.OpenOutput(key)
	if err != nil {
		return err
	}
	h, err := traces.ReadHeader(f)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	for _, l := range h.Logs {
		s := LogSummary{Index: l.Index, DurationS: math.Round(float64(l.DurationUs)/1000) / 1000, FlightModes: []string{}}
		if h.Kind == traces.KindRadio {
			s.Rows = l.Rows
		} else {
			s.Frames = l.Rows
		}
		s.Firmware = l.Info["firmware"]
		if m := l.Info["flight_modes"]; m != "" {
			s.FlightModes = strings.Split(m, ",")
		}
		s.Unreadable = l.Info[blackbox.UnreadableKey] == "true"
		if v, ok := l.Info["clean_end"]; ok {
			b := v == "true"
			s.CleanEnd = &b
		}
		res.Logs = append(res.Logs, s)
		for _, n := range l.Notes {
			res.Warnings = append(res.Warnings, fmt.Sprintf("log %d: %s", l.Index, n))
		}
	}
	return nil
}
