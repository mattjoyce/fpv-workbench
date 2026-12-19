package status

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/anam"
	"github.com/mattjoyce/fpv-workbench/internal/propose"
)

const (
	proposalNothing = "nothing to send"
	proposalSend    = "send these files in this order"
	proposalStale   = "rerun propose because stale"
	proposalUnknown = "proposal state unknown"
)

// Proposals is fpv's handoff at the report's Anam W. Send is ordered and empty
// unless every file was readable and fresh. The submitter's guards still apply.
type Proposals struct {
	State   string         `json:"state"` // ready, stale, or unknown
	Reason  string         `json:"reason,omitempty"`
	Verdict string         `json:"verdict"`
	Files   []ProposalFile `json:"files"`
	Send    []string       `json:"send"` // paths relative to the data root
}

// ProposalFile describes an existing proposal, including all-unchanged files.
// Counts and WatermarkMatches are absent when their answer is unknown.
// WatermarkMatches means guarded facts remain fresh, including at a newer W.
type ProposalFile struct {
	Path             string          `json:"path"`
	Source           string          `json:"source"`
	State            string          `json:"state"`
	Reason           string          `json:"reason,omitempty"`
	Watermark        *uint64         `json:"watermark,omitempty"`
	WatermarkMatches *bool           `json:"watermark_matches,omitempty"`
	Counts           *propose.Counts `json:"counts,omitempty"`
	Verdict          string          `json:"verdict"`
}

type pendingFile struct {
	file     ProposalFile
	pending  propose.Pending
	fresh    *bool
	freshErr error
}

type proposalView struct{ files []pendingFile }

func unknownProposals(reason string) Proposals {
	return Proposals{State: Unknown, Reason: reason, Verdict: proposalUnknown, Files: []ProposalFile{}, Send: []string{}}
}

// readProposals opens only the session date's outbox through the data root.
// A missing outbox means no proposals. Any other read failure remains unknown.
func readProposals(dataRoot, session string) (v proposalView, err error) {
	if len(session) < 10 { // propose requires a date, but status accepts older folder names
		return v, nil
	}
	root, err := os.OpenRoot(dataRoot)
	if err != nil {
		return v, err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	dir := path.Join("anam/out", session[:10])
	entries, err := fs.ReadDir(root.FS(), dir)
	if errors.Is(err, fs.ErrNotExist) {
		return v, nil
	}
	if err != nil {
		return v, err
	}
	prefix := "workbench-" + session + "-"
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ".jsonl") {
			continue
		}
		source := strings.TrimSuffix(strings.TrimPrefix(name, prefix), ".jsonl")
		if source != propose.Source && source != propose.SourceRecords {
			continue // including a different session whose name extends this one
		}
		f := pendingFile{file: ProposalFile{Path: path.Join(dir, name), Source: source}}
		f.pending, err = readProposal(root, f.file.Path, session, source)
		if err != nil {
			f.file.Reason = err.Error()
		}
		f.file.Watermark = f.pending.Watermark
		v.files = append(v.files, f)
	}
	slices.SortFunc(v.files, func(a, b pendingFile) int {
		order := []string{propose.Source, propose.SourceRecords}
		return cmp.Or(cmp.Compare(slices.Index(order, a.file.Source), slices.Index(order, b.file.Source)), strings.Compare(a.file.Path, b.file.Path))
	})
	return v, nil
}

func readProposal(root *os.Root, file, session, source string) (p propose.Pending, err error) {
	f, err := root.Open(file)
	if err != nil {
		return p, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	return propose.ReadPending(f, session, source)
}

// startFreshness starts as soon as holdings and the outbox are read, independently
// of cache and alignment. A blocked history read gets only the remaining deadline.
func startFreshness(ctx context.Context, h Holdings, proposals outcome[proposalView], holdings outcome[anam.Holdings], session string) <-chan outcome[proposalView] {
	if proposals.err != nil || holdings.err != nil {
		done := make(chan outcome[proposalView], 1)
		done <- proposals
		return done
	}
	deadline, _ := ctx.Deadline()
	return start(ctx, "proposal freshness", max(time.Until(deadline), time.Millisecond), func(ctx context.Context) (proposalView, error) {
		return checkFreshness(ctx, h, proposals.v, holdings.v, session)
	})
}

// checkFreshness returns values only, under the same source deadline as holdings.
func checkFreshness(ctx context.Context, h Holdings, view proposalView, holdings anam.Holdings, session string) (proposalView, error) {
	reader, _ := h.(propose.History)
	for i := range view.files {
		f := &view.files[i]
		if f.file.Reason != "" {
			continue
		}
		// A file with nothing to send needs no freshness, and a history read for it
		// would spend the deadline the pending file after it needs. A file that will
		// not predict is reported by markProposals with the same error.
		if counts, err := f.pending.Predict(holdings.Entries, f.file.Source); err != nil || counts.New+counts.Supersede == 0 {
			continue
		}
		fresh, err := f.pending.Fresh(ctx, reader, anam.Facets{W: holdings.W, Entries: holdings.Entries}, session, f.file.Source)
		f.fresh, f.freshErr = &fresh, err
	}
	return view, nil
}

func (r *Report) markProposals(read outcome[proposalView], holdings outcome[anam.Holdings]) (dependency bool) {
	r.Proposals = Proposals{State: "ready", Verdict: proposalNothing, Files: []ProposalFile{}, Send: []string{}}
	if read.err != nil {
		r.Proposals = unknownProposals("reading proposals: " + read.err.Error())
		return true
	}
	for _, pending := range read.v.files {
		f := pending.file
		f.State, f.Verdict = Unknown, "unknown"
		switch {
		case f.Reason != "":
			// The file was not read whole. Never publish partial counts.
		case holdings.err != nil:
			f.Reason = "Anam was not read"
		default:
			counts, err := pending.pending.Predict(holdings.v.Entries, f.Source)
			if err != nil {
				f.Reason = err.Error()
				break
			}
			if counts.New+counts.Supersede == 0 {
				// Already admitted files need no submission and cannot block the next
				// source, so their freshness is not asked and nothing of it can block.
				f.Counts = &counts
				f.State, f.Verdict = "ready", "unchanged"
				break
			}
			if pending.freshErr != nil {
				f.Reason = pending.freshErr.Error()
				break
			}
			f.Counts = &counts
			matches := pending.fresh != nil && *pending.fresh
			f.WatermarkMatches = &matches
			f.State, f.Verdict = "ready", "unchanged"
			switch {
			case !matches:
				f.State, f.Verdict = "stale", "stale"
				f.Reason = "guarded proposal facts changed since header W"
				if f.Watermark == nil {
					f.Reason = "proposal has no watermark"
				}
			default:
				f.Verdict = "pending"
				r.Proposals.Send = append(r.Proposals.Send, f.Path)
			}
		}
		if f.State == Unknown {
			dependency = true
			r.Proposals.State = Unknown
		} else if f.State == "stale" && r.Proposals.State != Unknown {
			r.Proposals.State = "stale"
		}
		r.Proposals.Files = append(r.Proposals.Files, f)
	}
	if holdings.err != nil {
		r.Proposals.State, r.Proposals.Reason = Unknown, "Anam was not read"
		dependency = true
	}
	r.Proposals.setVerdict()
	return dependency
}

func (v *Proposals) setVerdict() {
	switch v.State {
	case Unknown:
		v.Verdict, v.Send = proposalUnknown, []string{}
	case "stale":
		v.Verdict, v.Send = proposalStale, []string{}
	default:
		if len(v.Send) > 0 {
			v.Verdict = proposalSend
		}
	}
}

func (p *printer) proposals(v Proposals) {
	p.linef("proposals: %s", v.Verdict)
	if v.Reason != "" {
		p.linef("  %s", v.Reason)
	}
	for _, f := range v.Files {
		p.linef("  %s (%s)", f.Path, f.Source)
		if f.Counts != nil {
			p.linef("    %d new, %d supersede, %d unchanged", f.Counts.New, f.Counts.Supersede, f.Counts.Unchanged)
		} else {
			p.linef("    counts unknown")
		}
		watermark := "unknown"
		if f.Watermark != nil {
			watermark = fmt.Sprintf("%d, match unknown", *f.Watermark)
		}
		if f.WatermarkMatches != nil {
			watermark = "missing, does not match"
			if f.Watermark != nil {
				match := "stale at"
				if *f.WatermarkMatches {
					match = "fresh at"
				}
				watermark = fmt.Sprintf("%d, %s current W", *f.Watermark, match)
			}
		}
		p.linef("    watermark %s; %s", watermark, f.Verdict)
		if f.Reason != "" {
			p.linef("    %s", f.Reason)
		}
	}
	for i, file := range v.Send {
		p.linef("  send %d  %s", i+1, file)
	}
}
