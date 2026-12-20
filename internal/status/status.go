// Package status says what the workbench knows of one session, per evidence
// file: extracted or not, aligned or not, on Anam or not, and pending proposal files.
//
// It reads the session folder, the cache and Anam, and changes none of them.
// The aligned column is worked out from the cached traces by an Aligner, which
// likewise writes nothing, never runs extract and starts no tool of its own.
// Each source fails alone, and each is read whole under a deadline, so one
// that hangs (a stalled mount, a token file that never opens) is abandoned
// and costs one deadline. A silent data root stops the report, since there is
// then no file list. Anam down, a refused token, a cache that cannot be read
// or a decoder that cannot be asked its version leave the columns they feed
// "unknown", and the exit code says a dependency needs fixing. The report
// itself is a value built from those reads.
package status

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/anam"
	"github.com/mattjoyce/fpv-workbench/internal/blackbox"
	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/extract"
	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	"github.com/mattjoyce/fpv-workbench/internal/resolver"
	"github.com/mattjoyce/fpv-workbench/internal/session"
)

// ReportSchema names the status report in the CLI contract.
const ReportSchema = "workbench.status/2"

// The states of one column for one file.
const (
	Yes     = "yes"
	No      = "no"
	Failed  = "failed" // extracted only: the cached result is a failure
	Unknown = "unknown"
	// NotApplicable marks a column that does not apply to the file's kind, such
	// as extraction for a photo.
	NotApplicable = "n/a"
)

// The kinds of evidence file.
const (
	KindBlackbox = "blackbox"
	KindRadio    = "radio"
	KindVideo    = "video"
	KindAudio    = "audio"
	KindOther    = "other"
)

// The columns, as the summary names them.
const (
	ColExtracted = "extracted"
	ColAligned   = "aligned"
	ColAnam      = "on_anam"
)

// Mark is one column for one file.
type Mark struct {
	State        string `json:"state"`
	Reason       string `json:"reason,omitempty"`
	RetryMayHelp bool   `json:"retry_may_help,omitempty"`
}

// File is one evidence file and what is known of it.
type File struct {
	Path      string `json:"file"` // relative to the data root
	Kind      string `json:"kind"`
	SHA256    string `json:"sha256,omitempty"`
	Declared  bool   `json:"digest_declared"`
	Extracted Mark   `json:"extracted"`
	Aligned   Mark   `json:"aligned"`
	Anam      Mark   `json:"on_anam"`
	// AnamFacts are the ids of the live facts that name this file's bytes.
	AnamFacts []string `json:"anam_facts,omitempty"`
}

// AnamState is how the Anam read went.
type AnamState struct {
	// State is "answering" when the read worked, and "unknown" when it did not.
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
	// W is the watermark every fact was read at, set when Anam answered.
	W *uint64 `json:"w,omitempty"`
	// Session says whether Anam holds the session fact, set when Anam answered.
	Session *bool `json:"session_on_anam,omitempty"`
}

// Report is the one JSON document status writes.
type Report struct {
	Schema string `json:"schema"`
	// Version is the workbench version.
	Version string `json:"version"`
	Session string `json:"session"`
	// AnamSession is the session's id on Anam, "session:" and the folder name.
	AnamSession string    `json:"anam_session,omitempty"`
	OK          bool      `json:"ok"`
	Error       string    `json:"error,omitempty"`
	Anam        AnamState `json:"anam"`
	Files       []File    `json:"files"`
	Proposals   Proposals `json:"proposals"`
	// Summary counts the files in each state, per column.
	Summary map[string]map[string]int `json:"summary"`

	code int
}

// ExitCode follows the CLI contract: 0 when every source answered, 2 for an
// unknown session or a folder that is not valid evidence, and 3 when a
// dependency (the data root, the cache, the decoder, Anam or align) failed or
// did not answer, so some column, or the whole report, is unknown for that
// reason. A log that is not aligned because it is not extracted, or has no
// radio log to pair with, is a "no" and does not change the code.
func (r Report) ExitCode() int { return r.code }

// Holdings reads what Anam holds for a session's files. *anam.Reader is one.
type Holdings interface {
	Holdings(ctx context.Context, sessionID string) (anam.Holdings, error)
}

// Decoder says the version of blackbox_decode, which names a blackbox log's
// cache entry. Status asks the decoder once per run and every read that needs
// the version shares the answer, so the one tool a run starts is started once.
type Decoder func(ctx context.Context) (version string, err error)

// ErrDependency is what an Aligner's error wraps when something it needs, such
// as the cache or the decoder, did not answer. Status then exits 3.
var ErrDependency = errors.New("a dependency did not answer")

// Aligner says, per blackbox log, whether align placed it on the radio clock:
// yes with the method and confidence, no with the reason, or unknown when it
// could not tell. Paths are relative to the data root, and a blackbox log the
// map leaves out is not aligned. The radio log is the reference clock and
// video and audio are not placed yet, so they are not asked about.
//
// An Aligner changes nothing. It reads what is cached, never runs extract or
// any job, never writes the cache, and starts no tool: it takes the decoder's
// version from decoder. A "no" is an answer. An "unknown", and an error that
// wraps ErrDependency or config.ErrNotAnswering, say a dependency failed, and
// status exits 3.
type Aligner interface {
	Aligned(ctx context.Context, session string, decoder Decoder) (map[string]Mark, error)
}

// Options are the caller's sources and bounds.
type Options struct {
	// Version is the workbench version named in the report.
	Version string
	// Anam reads the facts on Anam. Nil leaves the column unknown.
	Anam Holdings
	// Align fills the aligned column. Nil leaves it unknown.
	Align Aligner
	// Deadline bounds the folder read, and then each source's whole read: the
	// cache (with the decoder's version), Anam (with the token file), proposals and align,
	// which run at once. Zero is 30 seconds.
	Deadline time.Duration
}

// ErrorReport is the report of a run that could not start, such as one whose
// config did not load. code is its exit code.
func ErrorReport(version, session string, err error, code int) Report {
	return Report{
		Schema: ReportSchema, Version: version, Session: session, Error: err.Error(), Files: []File{},
		Anam: AnamState{State: Unknown, Reason: "not read"}, Summary: summarize(nil), Proposals: unknownProposals("not read"), code: code,
	}
}

// Run builds the status of one session. It always returns a report.
func Run(ctx context.Context, cfg config.Config, name string, opt Options) Report {
	r := Report{Schema: ReportSchema, Version: opt.Version, Session: extract.SessionName(name), Files: []File{}, Anam: AnamState{State: Unknown}, Proposals: unknownProposals("not read")}
	if opt.Deadline <= 0 {
		opt.Deadline = 30 * time.Second
	}
	// The folder read and the hashing of undeclared logs run in one goroutine
	// under the deadline. On a hung mount that goroutine stays blocked in its
	// syscall and is abandoned; the report says the data root is not answering.
	local, err := config.WithinContext(ctx, "data root", opt.Deadline, func() (localView, error) { return readLocal(cfg.DataRoot, r.Session) })
	if err != nil {
		// A session that is not there, or a folder that is not valid evidence, is
		// the caller's input. A data root that is gone or silent, and a folder
		// the filesystem failed to read, are a dependency.
		r.Error, r.code = err.Error(), 2
		var root rootError
		if errors.Is(err, config.ErrNotAnswering) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.As(err, &root) || errors.Is(err, session.ErrUnreadable) {
			r.code = 3
		}
		r.Anam.Reason = "not read: the session folder could not be read"
		r.Summary = summarize(r.Files)
		return r
	}
	r.AnamSession = local.id
	files := make([]File, len(local.files))
	for i, lf := range local.files {
		files[i] = File{Path: lf.path, Kind: lf.kind, SHA256: lf.sha256, Declared: lf.declared}
	}
	// The cache, Anam, proposals and align are read at once, each under the deadline. A
	// read builds its own result and returns it; it shares nothing with the
	// report, so a read abandoned on a hung mount or a blocked token file cannot
	// change the report after Run has returned.
	var logs []localFile
	for _, lf := range local.files {
		if extract.JobFor(lf.path) != "" && local.hashErrs[lf.path] == nil {
			logs = append(logs, lf)
		}
	}
	decoder, stopDecoder := shareDecoder(ctx, cfg.BlackboxDecode, opt.Deadline)
	defer stopDecoder()
	// The sources share one deadline, from here. The freshness read gets what is left of it.
	sourceDeadline := time.Now().Add(opt.Deadline)
	cacheDone := start(ctx, "cache", opt.Deadline, func(ctx context.Context) (extractedView, error) { return readExtracted(ctx, cfg, logs, decoder), nil })
	anamDone := start(ctx, "anam", opt.Deadline, func(ctx context.Context) (anam.Holdings, error) { return readHoldings(ctx, opt.Anam, r.AnamSession) })
	alignDone := start(ctx, "align", opt.Deadline, func(ctx context.Context) (map[string]Mark, error) {
		return readAligned(ctx, opt.Align, r.Session, decoder)
	})
	proposalDone := start(ctx, "proposals", opt.Deadline, func(context.Context) (proposalView, error) {
		return readProposals(cfg.DataRoot, r.Session)
	})
	holdings := <-anamDone
	freshness := startFreshness(ctx, sourceDeadline, opt.Anam, <-proposalDone, holdings, r.AnamSession)
	dependency := markExtracted(files, local.hashErrs, <-cacheDone)
	dependency = r.markAnam(files, holdings) || dependency
	dependency = markAligned(files, <-alignDone) || dependency
	dependency = r.markProposals(<-freshness, holdings) || dependency
	r.Files = files
	r.Summary = summarize(files)
	if dependency {
		r.code = 3
	}
	r.OK = r.code == 0
	return r
}

// shareDecoder asks blackbox_decode for its version the first time the Decoder
// is called, and gives every later call the same answer. The ask runs under a
// context the status run owns, ended at the deadline, so it never outlives the
// run. A caller whose own context ends stops waiting and the others still get
// the answer. stop ends the ask and waits for the tool's group to be killed and
// reaped, so the process is gone before status returns; it is called once.
func shareDecoder(ctx context.Context, path string, deadline time.Duration) (decoder Decoder, stop func()) {
	pctx, cancel := context.WithTimeout(ctx, deadline)
	var once sync.Once
	var started atomic.Bool
	done := make(chan struct{})
	var version string
	var err error // both are written before done is closed, and read after it
	decoder = func(ctx context.Context) (string, error) {
		if pctx.Err() != nil { // the run is over, so no tool is started for it
			return "", pctx.Err()
		}
		once.Do(func() {
			started.Store(true)
			go func() {
				defer close(done)
				_, version, err = blackbox.Version(pctx, path)
			}()
		})
		select {
		case <-done:
			return version, err
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	stop = func() {
		cancel()
		if started.Load() {
			// The kill is bounded by the tool's own bound, so this waits a
			// couple of seconds at most.
			select {
			case <-done:
			case <-time.After(5 * time.Second):
			}
		}
	}
	return decoder, stop
}

// grace is how much longer than its deadline a source is waited for.
const grace = 250 * time.Millisecond

// outcome is what one source's read returned.
type outcome[T any] struct {
	v   T
	err error
}

// start reads one source in its own goroutine and returns the channel its one
// outcome arrives on. The read's context ends at d, and it is waited for a
// little longer, so a read that heeds its context stops and says why itself,
// and only one stuck where no context reaches, such as a syscall on a hung
// mount or the open of a token file that is a pipe, is abandoned. Its error
// then matches config.ErrNotAnswering.
func start[T any](ctx context.Context, what string, d time.Duration, read func(ctx context.Context) (T, error)) <-chan outcome[T] {
	done := make(chan outcome[T], 1)
	go func() {
		rctx, cancel := context.WithTimeout(ctx, d)
		defer cancel()
		v, err := config.WithinContext(ctx, what, d+grace, func() (T, error) { return read(rctx) })
		done <- outcome[T]{v, err}
	}()
	return done
}

// localFile is one evidence file as the folder read saw it.
type localFile struct {
	path, kind, sha256 string
	declared           bool
}

// localView is what the folder read returns: the session's id, its files in
// path order, and why a log without a declared digest could not be hashed.
type localView struct {
	id       string
	files    []localFile
	hashErrs map[string]error
}

// rootError marks a data root that is not there, as against a session that is
// not in it.
type rootError struct{ error }

func (e rootError) Unwrap() error { return e.error }

// statRoot is the first call that touches the data root, and the one a dead
// mount blocks. It is a variable so a test can make it hang.
var statRoot = os.Stat

// readLocal reads the session folder. A log the manifests do not list is hashed,
// since its bytes are its cache key; logs are small. A video or audio file is
// never hashed here.
func readLocal(dataRoot, name string) (localView, error) {
	info, err := statRoot(dataRoot)
	if err != nil {
		return localView{}, rootError{fmt.Errorf("data root: %w", err)}
	}
	// A data root that is a file is as unusable as one that is gone. It is the
	// machine's setting and not the caller's session, so it is a dependency.
	if !info.IsDir() {
		return localView{}, rootError{fmt.Errorf("data root: %s is not a directory", dataRoot)}
	}
	folder, err := session.ReadFolder(dataRoot, name)
	if err != nil {
		return localView{}, err
	}
	v := localView{id: folder.ID(), hashErrs: map[string]error{}}
	for _, ev := range folder.Evidence() {
		lf := localFile{path: ev.Path, kind: kindOf(ev.Path), sha256: ev.SHA256, declared: ev.SHA256 != ""}
		// A recording is a gigabyte on the share, and status never reads it.
		if !lf.declared && extract.JobFor(ev.Path) != "" && lf.kind != KindAudio {
			lf.sha256, err = hashFile(dataRoot, ev.Path)
			if err != nil {
				v.hashErrs[ev.Path] = err
			}
		}
		v.files = append(v.files, lf)
	}
	return v, nil
}

func hashFile(dataRoot, rel string) (digest string, err error) {
	root, err := os.OpenRoot(dataRoot)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	f, err := root.Open(rel)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// kindOf names a file's kind by where extract would put it and by extension.
func kindOf(p string) string {
	switch extract.JobFor(p) {
	case extract.DecodeJob:
		return KindBlackbox
	case extract.RadioJob:
		return KindRadio
	case extract.AudioJob:
		return KindAudio
	}
	switch strings.ToLower(path.Ext(p)) {
	case ".mov", ".mp4", ".avi", ".mkv", ".ts":
		return KindVideo
	case ".wav", ".mp3", ".flac", ".m4a", ".aac":
		return KindAudio
	}
	return KindOther
}

// extractedView is what the cache read learned: a mark per log, by path, and
// whether a dependency kept some log's state unknown.
type extractedView struct {
	marks      map[string]Mark
	dependency bool
}

// openCache opens the cache to read. It is a variable so a test can make it
// hang, as it would on a dead disk.
var openCache = jobs.OpenReader

// readExtracted reads the extracted state of each log from the cache: the
// cache's open, the decoder's version where a blackbox log needs it, and each
// manifest with its output.
func readExtracted(ctx context.Context, cfg config.Config, logs []localFile, decoder Decoder) extractedView {
	v := extractedView{marks: make(map[string]Mark, len(logs))}
	setAll := func(m Mark) {
		for _, f := range logs {
			v.marks[f.path] = m
		}
	}
	if len(logs) == 0 {
		return v
	}
	// The cache is opened to read, so status never makes it or claims it.
	store, err := openCache(cfg.CacheDir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		setAll(Mark{State: No, Reason: "the cache is empty: extract has not run on this machine", RetryMayHelp: true})
		return v
	case err != nil:
		setAll(Mark{State: Unknown, Reason: "cache: " + err.Error()})
		v.dependency = true
		return v
	}
	defer func() { _ = store.Close() }() // a read-only use; nothing to flush
	var decoderVersion string
	var decoderErr error
	if slices.ContainsFunc(logs, func(f localFile) bool { return f.kind == KindBlackbox }) {
		decoderVersion, decoderErr = decoder(ctx)
	}
	for _, f := range logs {
		job := extract.JobFor(f.path)
		if job == extract.AudioJob && !f.declared {
			// Its key is the digest of a gigabyte that status will not read, so the
			// cache cannot be asked. That is an answer, not a dependency that failed:
			// the manifests are where the digest is to come from.
			v.marks[f.path] = Mark{State: Unknown, Reason: "no SHA256SUMS entry names the recording's digest, which is its cache key, and status does not read the whole file to find it; extract reads it, and a manifest lets status answer"}
			continue
		}
		if job == extract.DecodeJob && decoderErr != nil {
			v.marks[f.path] = Mark{State: Unknown, Reason: "the decoder's version is part of the cache key, and blackbox_decode is not available: " + decoderErr.Error()}
			v.dependency = true
			continue
		}
		m, unread := lookup(store, extract.KeyFor(job, f.sha256, decoderVersion))
		v.marks[f.path] = m
		v.dependency = v.dependency || unread
	}
	return v
}

// markExtracted fills the extracted column from the cache read, or says why
// there is none. It reports whether a dependency kept a log's state unknown.
func markExtracted(files []File, hashErrs map[string]error, read outcome[extractedView]) (dependency bool) {
	for i := range files {
		f := &files[i]
		switch {
		case extract.JobFor(f.Path) == "":
			f.Extracted = Mark{State: NotApplicable}
		case hashErrs[f.Path] != nil:
			f.Extracted = Mark{State: Unknown, Reason: "reading the file for its sha256: " + hashErrs[f.Path].Error()}
			dependency = true
		case read.err != nil:
			f.Extracted = Mark{State: Unknown, Reason: read.err.Error()}
			dependency = true
		default:
			f.Extracted = read.v.marks[f.Path]
		}
	}
	return dependency || read.v.dependency
}

// lookup reads one cached result and checks its output, as extract does before
// it reuses one. A missing or damaged entry, or one whose output is gone or
// altered, or an older entry whose output cannot be checked, is not extracted:
// the next extract derives it. An entry the cache could not read, its manifest or its output, is unknown, and unread says so,
// since the cache is then a dependency that failed.
func lookup(store *jobs.Reader, key resolver.Key) (m Mark, unread bool) {
	got, err := store.Verify(key)
	switch {
	case errors.Is(err, jobs.ErrNoOutputDigest):
		return Mark{State: No, Reason: "older cache entry has no output digest; run extract to rebuild", RetryMayHelp: true}, false
	// A damaged entry before a missing one: an output that is gone is both.
	case errors.Is(err, jobs.ErrDamaged):
		return Mark{State: No, Reason: "the cache entry is damaged; extract derives it again", RetryMayHelp: true}, false
	case errors.Is(err, fs.ErrNotExist):
		return Mark{State: No, RetryMayHelp: true}, false
	case err != nil:
		return Mark{State: Unknown, Reason: "cache: " + err.Error()}, true
	case got.Result == extract.StatusOK:
		return Mark{State: Yes}, false
	}
	return Mark{State: Failed, Reason: got.Reason, RetryMayHelp: got.Retryable}, false
}

// onAnam reports whether a kind of file is named by a fact type on Anam: a
// blackbox log, a radio log, or a recording.
func onAnam(kind string) bool { return kind != KindOther }

// markAnam fills the Anam column from the Anam read. A file is on Anam when a
// live fact names its bytes, matched by sha256. A file with no known digest is
// matched by path.
func (r *Report) markAnam(files []File, read outcome[anam.Holdings]) (dependency bool) {
	if read.err != nil {
		r.Anam = AnamState{State: Unknown, Reason: read.err.Error()}
		for i := range files {
			files[i].Anam = Mark{State: NotApplicable}
			if onAnam(files[i].Kind) {
				files[i].Anam = Mark{State: Unknown, Reason: "Anam was not read", RetryMayHelp: true}
			}
		}
		return true
	}
	h := read.v
	r.Anam = AnamState{State: "answering", W: &h.W, Session: &h.Session}
	bySHA := map[string][]anam.FileFact{}
	byPath := map[string][]anam.FileFact{}
	for _, ff := range h.Files {
		bySHA[ff.SHA256] = append(bySHA[ff.SHA256], ff)
		byPath[ff.Path] = append(byPath[ff.Path], ff)
	}
	for i := range files {
		files[i].Anam, files[i].AnamFacts = matchAnam(files[i], bySHA, byPath)
	}
	return false
}

func readHoldings(ctx context.Context, h Holdings, id string) (anam.Holdings, error) {
	if h == nil {
		return anam.Holdings{}, errors.New("no Anam reader")
	}
	return h.Holdings(ctx, id)
}

func matchAnam(f File, bySHA, byPath map[string][]anam.FileFact) (Mark, []string) {
	if !onAnam(f.Kind) {
		return Mark{State: NotApplicable}, nil
	}
	if f.SHA256 == "" {
		if facts := byPath[f.Path]; len(facts) > 0 {
			return Mark{State: Yes, Reason: "matched by path: no sha256 is known for the file"}, factIDs(facts)
		}
		return Mark{State: No, Reason: "no sha256 is known for the file and no fact names its path"}, nil
	}
	if facts := bySHA[f.SHA256]; len(facts) > 0 {
		return Mark{State: Yes}, factIDs(facts)
	}
	if facts := byPath[f.Path]; len(facts) > 0 {
		return Mark{State: No, Reason: fmt.Sprintf("a fact names this path with other bytes (sha256 %.12s)", facts[0].SHA256)}, nil
	}
	return Mark{State: No}, nil
}

func factIDs(facts []anam.FileFact) []string {
	ids := make([]string, len(facts))
	for i, ff := range facts {
		ids[i] = ff.ID
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

// notAligned is the aligned column of a file that align does not place: the
// radio log, which is the reference clock the others are placed on, and video
// and audio, which are not placed yet. Any other file is not a log at all.
func notAligned(kind string) Mark {
	switch kind {
	case KindRadio:
		return Mark{State: NotApplicable, Reason: "the radio log is the reference clock the others are placed on"}
	case KindVideo:
		return Mark{State: NotApplicable, Reason: "align places blackbox logs; video is placed by rung 3.2"}
	case KindAudio:
		return Mark{State: NotApplicable, Reason: "align places a recording by the tone of its motors (rung 7.1), and status does not run that fit"}
	}
	return Mark{State: NotApplicable}
}

var errNoAligner = errors.New("no aligner")

func readAligned(ctx context.Context, a Aligner, name string, decoder Decoder) (map[string]Mark, error) {
	if a == nil {
		return nil, errNoAligner
	}
	placed, err := a.Aligned(ctx, name, decoder)
	if err != nil {
		return nil, fmt.Errorf("align: %w", err)
	}
	return placed, nil
}

// markAligned fills the aligned column from the align read: for a blackbox log
// yes, no or unknown as the aligner said, and not applicable for any other
// file. An aligner that fails leaves the column unknown with its reason, and
// so does one that does not answer, or that could not tell for a log. Each
// leaves a log unknown, which is a dependency that failed, so each is reported
// as one and status exits 3. A "no" is an answer and is not.
func markAligned(files []File, read outcome[map[string]Mark]) (dependency bool) {
	// An error from the aligner as a whole is a failed dependency whatever rows
	// there are: a session with no blackbox log to leave unknown is still one
	// the aligner could not read. Only the missing aligner of a caller that gave
	// none is its own choice.
	dependency = read.err != nil && !errors.Is(read.err, errNoAligner)
	for i := range files {
		f := &files[i]
		switch {
		case f.Kind != KindBlackbox:
			f.Aligned = notAligned(f.Kind)
		case read.err != nil:
			f.Aligned = Mark{State: Unknown, Reason: read.err.Error()}
		default:
			m, ok := read.v[f.Path]
			if !ok {
				// A log the aligner did not see, such as one that went between
				// status's read of the folder and align's, is not known to be
				// unaligned: it was not looked at.
				m = Mark{State: Unknown, Reason: "align did not report on this file", RetryMayHelp: true}
			}
			f.Aligned = m
			dependency = dependency || m.State == Unknown
		}
	}
	return dependency || errors.Is(read.err, config.ErrNotAnswering) || errors.Is(read.err, ErrDependency)
}

func summarize(files []File) map[string]map[string]int {
	out := map[string]map[string]int{ColExtracted: {}, ColAligned: {}, ColAnam: {}}
	for _, f := range files {
		out[ColExtracted][f.Extracted.State]++
		out[ColAligned][f.Aligned.State]++
		out[ColAnam][f.Anam.State]++
	}
	return out
}

// sortedStates lists a column's counts in a fixed order, for the text form.
func sortedStates(counts map[string]int) []string {
	order := []string{Yes, Failed, No, Unknown, NotApplicable}
	states := make([]string, 0, len(counts))
	for s := range counts {
		states = append(states, s)
	}
	slices.SortFunc(states, func(a, b string) int {
		return cmp.Compare(slices.Index(order, a), slices.Index(order, b))
	})
	return states
}
