package propose

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/mattjoyce/fpv-workbench/internal/wire"
)

// File is a proposal file that is not the analysis file: its path below the
// target root and its bytes.
type File struct {
	Rel   string
	Bytes []byte
}

// finish turns the facts into lines, in the order they were made (the flights by
// pack, the events in time), checks them against the live definitions, says what
// each would do to Anam and puts it all in the report.
func (b *recBuild) finish() error {
	for _, f := range b.order {
		raw, err := marshal(map[string]json.RawMessage(f.Fields))
		if err != nil {
			return fmt.Errorf("%w: %s %s: %w", ErrInvalid, f.Type, f.ID, err)
		}
		h, err := wire.Hash(raw)
		if err != nil {
			return fmt.Errorf("%w: %s %s: %w", ErrInvalid, f.Type, f.ID, err)
		}
		b.lines = append(b.lines, line{typ: f.Type, id: f.ID, payload: raw, hash: h})
	}
	if err := b.validate(); err != nil {
		return err
	}
	if err := b.diff(); err != nil {
		return err
	}
	b.summarise()
	b.rep.Records = b.rr
	if len(b.lines) == 0 {
		return nil
	}
	b.rel = path.Join(b.in.Session[:10], "workbench-"+b.in.Session+"-"+SourceRecords+".jsonl")
	b.bytes = b.render()
	sum := sha256.Sum256(b.bytes)
	b.rep.Files = append(b.rep.Files, FileReport{Source: SourceRecords, Path: b.rel, Lines: len(b.lines), Bytes: len(b.bytes), SHA256: hex.EncodeToString(sum[:])})
	return nil
}

// validate checks every line against the live definition of its type.
func (b *recBuild) validate() error {
	var bad []string
	for _, l := range b.lines {
		if err := b.defs[l.typ].check(l.id, l.payload); err != nil {
			bad = append(bad, err.Error())
		}
	}
	if len(bad) == 0 {
		return nil
	}
	more := ""
	if len(bad) > 3 {
		more = fmt.Sprintf(" (and %d more)", len(bad)-3)
		bad = bad[:3]
	}
	return fmt.Errorf("%w: %s%s", ErrInvalid, strings.Join(bad, "; "), more)
}

// diff says what a submission of each line would do, by Anam's own hash rule.
func (b *recBuild) diff() error {
	for _, l := range b.lines {
		fr := FactReport{Type: l.typ, ID: l.id, Hash: l.hash, Outcome: OutcomeNew}
		c := b.rep.Summary[l.typ]
		if e, ok := b.live[l.typ+"\x00"+l.id]; ok {
			fr.Held = e.ContentHash
			if e.ContentHash == l.hash {
				fr.Outcome = OutcomeUnchanged
				c.Unchanged++
			} else {
				fr.Outcome = OutcomeSupersede
				c.Supersede++
				var err error
				if fr.Changes, err = diffPayloads(e.Payload, l.payload); err != nil {
					return err
				}
			}
		} else {
			c.New++
		}
		b.rep.Summary[l.typ] = c
		b.rep.Facts = append(b.rep.Facts, fr)
	}
	return nil
}

// summarise puts what was kept from Anam, the judgement that named nothing and the
// carried fields in the report.
func (b *recBuild) summarise() {
	for _, f := range b.order {
		if f.Kept != nil {
			b.rr.Kept = append(b.rr.Kept, *f.Kept)
		}
	}
	for _, f := range b.order {
		if j := f.Judgement; j != nil && (j.Summary != "" || j.Title != "" && f.Type == TypeEvent) {
			b.rr.NeedsOK = append(b.rr.NeedsOK, f.ID)
		}
	}
	slices.SortFunc(b.rr.NotFound, func(x, y NotFound) int { return strings.Compare(x.ID, y.ID) })
	for _, k := range slices.Sorted(maps.Keys(b.meta.Judgement)) {
		if (strings.HasPrefix(k, "event:") || strings.HasPrefix(k, "flight:")) && b.facts[k] == nil {
			b.rr.UnusedJudgement = append(b.rr.UnusedJudgement, k)
		}
	}
	slices.SortFunc(b.rep.Carried, func(x, y Carried) int {
		return cmp.Or(strings.Compare(x.Type, y.Type), strings.Compare(x.Field, y.Field))
	})
}

// render writes the file as the analysis file is written: a header of // lines
// and one canonical envelope a line.
func (b *recBuild) render() []byte {
	var out bytes.Buffer
	fmt.Fprintf(&out, "// source: %s\n// workbench: %s\n// session: session:%s\n", SourceRecords, b.in.Version, b.in.Session)
	var defs []string
	for _, typ := range RecordTypes {
		defs = append(defs, fmt.Sprintf("%s v%d", typ, b.defs[typ].Version))
	}
	fmt.Fprintf(&out, "// definitions: %s\n", strings.Join(defs, ", "))
	for _, l := range b.lines {
		fmt.Fprintf(&out, "{\"payload\":%s,\"type\":%q}\n", l.payload, l.typ)
	}
	return out.Bytes()
}

// incomplete is the stop for inputs the detector could not read: the events of a
// log that would not read are missing, so the proposal does not stand for the whole
// session. A retry may fix it (exit 3, nothing written), or no retry would, and the
// rest is written and the run is not ok (exit 1), as the analysis proposal does.
func (b *recBuild) incomplete() error {
	if len(b.failed) == 0 {
		return nil
	}
	retry := false
	var names []string
	for _, s := range b.failed {
		retry = retry || s.RetryMayHelp
		names = append(names, s.File)
		b.rep.Held = append(b.rep.Held, Held{Kind: "event", What: s.File, Reason: ReasonFileFailed, Detail: s.Reason})
	}
	err := fmt.Errorf("%w: the detector could not read %d inputs (%s), so their events are missing", ErrIncomplete, len(names), strings.Join(slices.Compact(names), ", "))
	if retry {
		return fmt.Errorf("%w: %w", ErrRetryable, err)
	}
	return fmt.Errorf("%w: %w", err, ErrPartial)
}
