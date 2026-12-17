package propose

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/mattjoyce/fpv-workbench/internal/align"
	"github.com/mattjoyce/fpv-workbench/internal/wire"
)

// Report is the one JSON document the command writes to stdout.
type Report struct {
	Schema  string `json:"schema"`
	Version string `json:"version"`
	Session string `json:"session"`
	OK      bool   `json:"ok"`
	Error   string `json:"error,omitempty"`
	// Anam is the watermark the diff was made at. The diff is a prediction from
	// Anam's hash rule: nothing is submitted.
	Anam *AnamInfo `json:"anam,omitempty"`
	// Definitions are the live definition versions the payloads were checked against.
	Definitions map[string]int `json:"definitions"`
	// Zone is the zone of Anam's definitions, the one the session's local times are in.
	Zone string `json:"zone,omitempty"`
	// Assumptions are the provisional choices this run made, each one for Matt.
	Assumptions []string     `json:"assumptions"`
	Files       []FileReport `json:"files"`
	// Summary counts each type's facts by what a submission would do.
	Summary map[string]Counts `json:"summary"`
	Facts   []FactReport      `json:"facts"`
	// Held lists what was measured and not proposed, and why.
	Held []Held `json:"held"`
	// StaleSynced lists the evidence facts of this session that Anam holds with a
	// synced time, whose placement is held or retired in this run: nothing here
	// supersedes them, and the time they carry no longer rests on a placement.
	StaleSynced []Stale `json:"stale_synced"`
	// Carried lists the fields the workbench does not measure, which this run took
	// from the fact Anam holds so that nothing is removed. They are carried and not
	// measured, and the workbench's own call, for Matt to overrule.
	Carried []Carried `json:"carried"`
	// ClipPlacements are every clip placement align made and what became of it. They
	// are written when the live analysis.placement is version 2 or later, and
	// reported and not written while it is version 1, which has no field for a clip's
	// clock rate (Q4, Matt, 2026-12-13).
	ClipPlacements []ClipReport `json:"clip_placements"`
	// Packs are reported and are not facts (Q8, Matt, 2026-12-13).
	Packs align.Packs `json:"packs"`
	// ToResend lists facts of other sources that name a fact this proposal
	// supersedes, for rung 4.2 or Claude in fpv.
	ToResend []Resend `json:"to_resend"`
	// Records is what is particular to the records file, of flights and events
	// (rung 4.2).
	Records *RecordsReport `json:"records,omitempty"`
}

func newReport(in Input) *Report {
	return &Report{Schema: ReportSchema, Version: in.Version, Session: in.Session, Definitions: map[string]int{},
		Assumptions: []string{}, Files: []FileReport{}, Summary: map[string]Counts{}, Facts: []FactReport{},
		Held: []Held{}, StaleSynced: []Stale{}, Carried: []Carried{}, ClipPlacements: []ClipReport{}, ToResend: []Resend{}, Packs: in.Align.Packs}
}

// StoppedReport is the report of a run that stopped before it had anything to
// say: every list is empty and not absent, so the JSON has one shape.
func StoppedReport(version, session string, err error) Report {
	r := newReport(Input{Session: session, Version: version})
	r.Error = err.Error()
	return *r
}

// AnamInfo says what the diff was read from.
type AnamInfo struct {
	W uint64 `json:"w"`
}

// FileReport says what became of the file.
type FileReport struct {
	Source string `json:"source"`
	Path   string `json:"path"`
	Lines  int    `json:"lines"`
	Bytes  int    `json:"bytes"`
	SHA256 string `json:"sha256"`
	// Outcome is "written", "unchanged", or empty when nothing was written.
	Outcome string `json:"outcome,omitempty"`
}

// Counts are a type's facts by what a submission would do.
type Counts struct {
	New       int `json:"new"`
	Supersede int `json:"supersede"`
	Unchanged int `json:"unchanged"`
}

// The outcomes of a fact against Anam.
const (
	OutcomeNew       = "new"
	OutcomeSupersede = "supersede"
	OutcomeUnchanged = "unchanged"
)

// FactReport is one line of the file and what a submission would do with it.
type FactReport struct {
	Type    string `json:"type"`
	ID      string `json:"id"`
	Outcome string `json:"outcome"`
	// Hash is the predicted content hash: the SHA-256 of the canonical payload.
	Hash string `json:"hash"`
	// Held is the hash Anam holds, for a supersession.
	Held string `json:"held,omitempty"`
	// Kept says that the time Anam holds for this recording stands, and why. It
	// is the held time that the line carries, so a rerun on another machine is a
	// no-op.
	Kept string `json:"kept,omitempty"`
	// Changes lists the fields a supersession changes.
	Changes []Change `json:"changes,omitempty"`
}

// Held is something measured that is not proposed.
type Held struct {
	Kind   string `json:"kind"`
	What   string `json:"what"`
	Reason string `json:"reason"`
	Detail string `json:"detail,omitempty"`
}

// Carried is a field of some facts that the workbench did not measure and took
// from what Anam holds.
type Carried struct {
	Type  string   `json:"type"`
	Field string   `json:"field"`
	Why   string   `json:"why"`
	Facts []string `json:"facts"`
}

func (b *build) carriedReport() {
	for k, ids := range b.carried {
		slices.Sort(ids)
		b.rep.Carried = append(b.rep.Carried, Carried{Type: k[0], Field: k[1], Why: b.carryWhy[k], Facts: ids})
	}
	slices.SortFunc(b.rep.Carried, func(a, c Carried) int {
		return cmp.Or(strings.Compare(a.Type, c.Type), strings.Compare(a.Field, c.Field))
	})
}

// Stale is an evidence fact on Anam whose synced time has lost its placement.
type Stale struct {
	Type  string `json:"type"`
	ID    string `json:"id"`
	Basis string `json:"basis"`
	Why   string `json:"why"`
}

// ClipReport is a clip's placement on a log.
type ClipReport struct {
	Recording     string  `json:"recording"`
	Reference     string  `json:"reference"`
	Method        string  `json:"method"`
	OffsetMs      int64   `json:"offset_ms"`
	UncertaintyMs *int64  `json:"uncertainty_ms,omitempty"`
	ChainMs       *int64  `json:"chain_uncertainty_ms,omitempty"`
	Correlation   float64 `json:"correlation"`
	ResidualPx    float64 `json:"residual_px"`
	ClipRate      float64 `json:"clip_rate"`
	// Status says whether the placement is written, whether it is the one the
	// recording's time rests on, or why it was held.
	Status string `json:"status"`
}

// Resend is a fact of another producer that names a fact this proposal supersedes.
type Resend struct {
	Type   string `json:"type"`
	ID     string `json:"id"`
	Source string `json:"source"`
	// Names is the fact of this proposal that it names.
	Names string `json:"names"`
}

func marshal(payload any) ([]byte, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return wire.Canonical(raw)
}

// validate checks every line against the live definition of its type. A
// mismatch stops the proposal, naming the first few.
func (b *build) validate() error {
	var bad []string
	for _, l := range b.lines {
		if err := b.defs[l.typ].check(l.id, l.payload); err != nil {
			message := err.Error()
			if l.typ == TypeVideoQuality && b.defs[l.typ].Version == 1 {
				message += ". Matt must rehearse definitions/media.video-quality.json v2 on the scratch record and publish it before real submission"
			}
			bad = append(bad, message)
		}
	}
	if len(bad) > 0 {
		more := ""
		if len(bad) > 3 {
			more = fmt.Sprintf(" (and %d more)", len(bad)-3)
			bad = bad[:3]
		}
		return fmt.Errorf("%w: %s%s", ErrInvalid, strings.Join(bad, "; "), more)
	}
	return nil
}

// diff compares each line with the fact Anam holds for its id. A fact is
// unchanged when the SHA-256 of its canonical payload equals the hash Anam keeps,
// which is Anam's own rule (review 3.3 Q1, B2), so the prediction needs no Anam
// code and no submission.
func (b *build) diff(ctx context.Context) error {
	var err error
	b.rep.Anam = &AnamInfo{W: b.facets.W}
	for _, l := range b.lines {
		f := FactReport{Type: l.typ, ID: l.id, Hash: l.hash, Outcome: OutcomeNew, Kept: b.kept[l.id]}
		c := b.rep.Summary[l.typ]
		if e, ok := b.live[l.typ+"\x00"+l.id]; ok {
			f.Held = e.ContentHash
			if e.ContentHash == l.hash {
				f.Outcome = OutcomeUnchanged
				c.Unchanged++
			} else {
				f.Outcome = OutcomeSupersede
				c.Supersede++
				if f.Changes, err = diffPayloads(e.Payload, l.payload); err != nil {
					return err
				}
			}
		} else {
			c.New++
		}
		b.rep.Summary[l.typ] = c
		b.rep.Facts = append(b.rep.Facts, f)
	}
	if len(b.lines) > 0 {
		file := b.render()
		sum := sha256.Sum256(file)
		b.rep.Files = append(b.rep.Files, FileReport{Source: Source, Path: b.rel(), Lines: len(b.lines), Bytes: len(file), SHA256: hex.EncodeToString(sum[:])})
	}
	return b.resend(ctx)
}

func (b *build) rel() string {
	return b.in.Session[:10] + "/workbench-" + b.in.Session + "-" + Source + ".jsonl"
}

// resend lists the flights and events on Anam that name a fact this proposal
// supersedes. They are other producers' facts, and their times were derived
// from the ones that move (review 3.3 P3).
func (b *build) resend(ctx context.Context) error {
	var moved []string
	for _, f := range b.rep.Facts {
		if f.Outcome == OutcomeSupersede && f.Type != TypePlacement {
			moved = append(moved, f.ID)
		}
	}
	if len(moved) == 0 {
		return nil
	}
	others, err := b.in.Record.Facets(ctx, "activity.flight", "activity.flight-event")
	if err != nil {
		return fmt.Errorf("%w: reading flights and events: %w", ErrNotAnswering, err)
	}
	for _, e := range others.Entries {
		var p struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(e.Payload, &p)
		for _, id := range moved {
			if bytes.Contains(e.Payload, []byte(`"`+id+`"`)) {
				b.rep.ToResend = append(b.rep.ToResend, Resend{Type: e.Type, ID: p.ID, Names: id, Source: e.Source})
			}
		}
	}
	sort.Slice(b.rep.ToResend, func(i, j int) bool {
		a, c := b.rep.ToResend[i], b.rep.ToResend[j]
		return a.Type+a.ID+a.Names < c.Type+c.ID+c.Names
	})
	return nil
}
