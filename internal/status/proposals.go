package status

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"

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
	file    ProposalFile
	pending propose.Pending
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

func (r *Report) markProposals(read outcome[proposalView], holdings outcome[anam.Holdings]) (dependency bool) {
	r.Proposals = Proposals{State: "ready", Verdict: proposalNothing, Files: []ProposalFile{}, Send: []string{}}
	if read.err != nil {
		r.Proposals = unknownProposals("reading proposals: " + read.err.Error())
		return true
	}
	for _, pending := range read.v.files {
		f := pending.file
		f.State, f.Verdict = Unknown, proposalUnknown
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
			f.Counts = &counts
			matches := f.Watermark != nil && *f.Watermark == holdings.v.W
			f.WatermarkMatches = &matches
			f.State, f.Verdict = "ready", proposalNothing
			if !matches {
				f.State, f.Verdict = "stale", proposalStale
				f.Reason = "proposal watermark differs from current W"
				if f.Watermark == nil {
					f.Reason = "proposal has no watermark"
				}
			} else if counts.New+counts.Supersede > 0 {
				f.Verdict = proposalSend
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
	switch r.Proposals.State {
	case Unknown:
		r.Proposals.Verdict, r.Proposals.Send = proposalUnknown, []string{}
	case "stale":
		r.Proposals.Verdict, r.Proposals.Send = proposalStale, []string{}
	default:
		if len(r.Proposals.Send) > 0 {
			r.Proposals.Verdict = proposalSend
		}
	}
	return dependency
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
				match := "does not match"
				if *f.WatermarkMatches {
					match = "matches"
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
