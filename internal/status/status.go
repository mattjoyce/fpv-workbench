// Package status says what the workbench knows of one session, per evidence
// file: extracted or not, aligned or not, proposed or not, on Anam or not.
//
// It reads the session folder, the cache and Anam, and changes none of them.
// Each source fails alone. A silent data root stops the report,
// since there is then no file list. Anam down, a refused token, a cache that
// cannot be opened or a decoder that cannot be asked its version leave the
// columns they feed "unknown", and the exit code says a dependency needs
// fixing. The report itself is a value built from those reads.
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
const ReportSchema = "workbench.status/1"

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
	ColProposed  = "proposed"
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
	Proposed  Mark   `json:"proposed"`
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
	// Summary counts the files in each state, per column.
	Summary map[string]map[string]int `json:"summary"`

	code int
}

// ExitCode follows the CLI contract: 0 when every source answered, 2 for an
// unknown session, and 3 when a dependency (the data root, the cache, the
// decoder or Anam) did not answer, so some column is unknown for that reason.
func (r Report) ExitCode() int { return r.code }

// Holdings reads what Anam holds for a session's files. *anam.Reader is one.
type Holdings interface {
	Holdings(ctx context.Context, sessionID string) (anam.Holdings, error)
}

// Aligner says, per evidence path, whether align placed the file on the radio
// clock. Paths are relative to the data root, and a file the map leaves out is
// not aligned.
type Aligner interface {
	Aligned(ctx context.Context, session string) (map[string]Mark, error)
}

// Options are the caller's sources and bounds.
type Options struct {
	// Version is the workbench version named in the report.
	Version string
	// Anam reads the facts on Anam. Nil leaves the column unknown.
	Anam Holdings
	// Align fills the aligned column. Nil leaves it unknown.
	Align Aligner
	// Deadline bounds the folder read and the Anam read. Zero is 30 seconds.
	Deadline time.Duration
}

// ErrorReport is the report of a run that could not start, such as one whose
// config did not load. code is its exit code.
func ErrorReport(version, session string, err error, code int) Report {
	return Report{
		Schema: ReportSchema, Version: version, Session: session, Error: err.Error(), Files: []File{},
		Anam: AnamState{State: Unknown, Reason: "not read"}, Summary: summarize(nil), code: code,
	}
}

// Run builds the status of one session. It always returns a report.
func Run(ctx context.Context, cfg config.Config, name string, opt Options) Report {
	r := Report{Schema: ReportSchema, Version: opt.Version, Session: extract.SessionName(name), Files: []File{}, Anam: AnamState{State: Unknown}}
	if opt.Deadline <= 0 {
		opt.Deadline = 30 * time.Second
	}
	// The folder read and the hashing of undeclared logs run in one goroutine
	// under the deadline. On a hung mount that goroutine stays blocked in its
	// syscall and is abandoned; the report says the data root is not answering.
	local, err := config.Within("data root", opt.Deadline, func() (localView, error) { return readLocal(cfg.DataRoot, r.Session) })
	if err != nil {
		r.Error, r.code = err.Error(), 2
		var root rootError
		if errors.Is(err, config.ErrNotAnswering) || errors.As(err, &root) {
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
	dependency := false
	dependency = markExtracted(ctx, cfg, files, local.hashErrs) || dependency
	dependency = r.markAnam(ctx, opt, files) || dependency
	markAligned(ctx, opt.Align, r.Session, files)
	markProposed(files)
	r.Files = files
	r.Summary = summarize(files)
	if dependency {
		r.code = 3
	}
	r.OK = r.code == 0
	return r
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
	if _, err := statRoot(dataRoot); err != nil {
		return localView{}, rootError{fmt.Errorf("data root: %w", err)}
	}
	folder, err := session.ReadFolder(dataRoot, name)
	if err != nil {
		return localView{}, err
	}
	v := localView{id: folder.ID(), hashErrs: map[string]error{}}
	for _, ev := range folder.Evidence() {
		lf := localFile{path: ev.Path, kind: kindOf(ev.Path), sha256: ev.SHA256, declared: ev.SHA256 != ""}
		if !lf.declared && extract.JobFor(ev.Path) != "" {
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
	}
	switch strings.ToLower(path.Ext(p)) {
	case ".mov", ".mp4", ".avi", ".mkv", ".ts":
		return KindVideo
	case ".wav", ".mp3", ".flac", ".m4a", ".aac":
		return KindAudio
	}
	return KindOther
}

// markExtracted fills the extracted column from the cache. It reports whether a
// dependency kept a log's state unknown.
func markExtracted(ctx context.Context, cfg config.Config, files []File, hashErrs map[string]error) (dependency bool) {
	var logs []*File
	for i := range files {
		if extract.JobFor(files[i].Path) == "" {
			files[i].Extracted = Mark{State: NotApplicable}
			continue
		}
		logs = append(logs, &files[i])
	}
	if len(logs) == 0 {
		return false
	}
	setAll := func(m Mark) {
		for _, f := range logs {
			f.Extracted = m
		}
	}
	// The cache is opened to read, so status never makes it or claims it.
	store, err := jobs.OpenReader(cfg.CacheDir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		setAll(Mark{State: No, Reason: "the cache is empty: extract has not run on this machine", RetryMayHelp: true})
		return false
	case err != nil:
		setAll(Mark{State: Unknown, Reason: "cache: " + err.Error()})
		return true
	}
	defer func() { _ = store.Close() }() // a read-only use; nothing to flush
	var decoderVersion string
	var decoderErr error
	if slices.ContainsFunc(logs, func(f *File) bool { return f.Kind == KindBlackbox }) {
		_, decoderVersion, decoderErr = blackbox.Version(ctx, cfg.BlackboxDecode)
	}
	for _, f := range logs {
		job := extract.JobFor(f.Path)
		switch {
		case hashErrs[f.Path] != nil:
			f.Extracted = Mark{State: Unknown, Reason: "reading the file for its sha256: " + hashErrs[f.Path].Error()}
			dependency = true
		case job == extract.DecodeJob && decoderErr != nil:
			f.Extracted = Mark{State: Unknown, Reason: "the decoder's version is part of the cache key, and blackbox_decode is not available: " + decoderErr.Error()}
			dependency = true
		default:
			var unread bool
			f.Extracted, unread = lookup(store, extract.KeyFor(job, f.SHA256, decoderVersion))
			dependency = dependency || unread
		}
	}
	return dependency
}

// lookup reads one cached result and checks its output, as extract does before
// it reuses one. A missing or damaged entry, or one whose output is gone or
// altered, is not extracted: the next extract derives it. An entry the cache
// could not read is unknown, and unread says so, since the cache is then a
// dependency that failed.
func lookup(store *jobs.Reader, key resolver.Key) (m Mark, unread bool) {
	got, err := store.Verify(key)
	switch {
	// A damaged entry first: an output that is gone is damaged and not there.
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

// markAnam fills the Anam column. A file is on Anam when a live fact names its
// bytes, matched by sha256. A file with no known digest is matched by path.
func (r *Report) markAnam(ctx context.Context, opt Options, files []File) (dependency bool) {
	h, err := readHoldings(ctx, opt, r.AnamSession)
	if err != nil {
		r.Anam = AnamState{State: Unknown, Reason: err.Error()}
		for i := range files {
			files[i].Anam = Mark{State: NotApplicable}
			if onAnam(files[i].Kind) {
				files[i].Anam = Mark{State: Unknown, Reason: "Anam was not read", RetryMayHelp: true}
			}
		}
		return true
	}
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

func readHoldings(ctx context.Context, opt Options, id string) (anam.Holdings, error) {
	if opt.Anam == nil {
		return anam.Holdings{}, errors.New("no Anam reader")
	}
	ctx, cancel := context.WithTimeout(ctx, opt.Deadline)
	defer cancel()
	return opt.Anam.Holdings(ctx, id)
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

// alignable reports whether align places a kind of file. The radio log is the
// clock the others are placed on.
func alignable(kind string) bool {
	return kind == KindBlackbox || kind == KindVideo || kind == KindAudio
}

// notWired is the reason the aligned column is unknown until align is wired in.
const notWired = "align is not wired into status yet (rung 3.1)"

// markAligned fills the aligned column from the aligner.
//
// TODO(rung 3.1): wire internal/align in cmd/workbench once PR #1 is on main,
// with an adapter from its workbench.align/1 report to an Aligner.
func markAligned(ctx context.Context, a Aligner, name string, files []File) {
	var placed map[string]Mark
	reason := notWired
	if a != nil {
		var err error
		if placed, err = a.Aligned(ctx, name); err != nil {
			reason, placed = "align: "+err.Error(), nil
		} else {
			reason = ""
		}
	}
	for i := range files {
		switch {
		case !alignable(files[i].Kind):
			files[i].Aligned = Mark{State: NotApplicable}
		case placed == nil && reason != "":
			files[i].Aligned = Mark{State: Unknown, Reason: reason}
		default:
			m, ok := placed[files[i].Path]
			if !ok {
				m = Mark{State: No}
			}
			files[i].Aligned = m
		}
	}
}

// markProposed fills the proposed column. The workbench writes no proposals
// before rung 3.3, and the facts files anam_measure.py writes in fpv are not
// read, so a measured file's state is unknown.
func markProposed(files []File) {
	for i := range files {
		files[i].Proposed = Mark{State: NotApplicable}
		if onAnam(files[i].Kind) {
			files[i].Proposed = Mark{State: Unknown, Reason: "workbench propose is rung 3.3; proposals from anam_measure.py are not read"}
		}
	}
}

func summarize(files []File) map[string]map[string]int {
	out := map[string]map[string]int{ColExtracted: {}, ColAligned: {}, ColProposed: {}, ColAnam: {}}
	for _, f := range files {
		out[ColExtracted][f.Extracted.State]++
		out[ColAligned][f.Aligned.State]++
		out[ColProposed][f.Proposed.State]++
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
