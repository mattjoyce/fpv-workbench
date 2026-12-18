package propose

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/mattjoyce/fpv-workbench/internal/anam"
	"github.com/mattjoyce/fpv-workbench/internal/wire"
)

// Pending is an existing proposal, read without running any analysis or job.
// A missing watermark is kept as nil so the caller can report it as stale.
type Pending struct {
	Watermark *uint64
	lines     []line
}

// ReadPending checks the envelope and ownership headers of a proposal. Errors
// name a line number rather than copying payloads into the status report.
func ReadPending(r io.Reader, session, source string) (Pending, error) {
	var p Pending
	types := Types
	if source == SourceRecords {
		types = RecordTypes
	} else if source != Source {
		return p, errors.New("unsupported proposal source")
	}
	headers := map[string]string{}
	seen := map[string]bool{}
	scan := bufio.NewScanner(r)
	scan.Buffer(make([]byte, 4096), 4*1024*1024)
	n := 0
	for scan.Scan() {
		n++
		text := strings.TrimSpace(scan.Text())
		if text == "" {
			continue
		}
		if strings.HasPrefix(text, "//") {
			key, value, ok := strings.Cut(strings.TrimSpace(strings.TrimPrefix(text, "//")), ":")
			if ok && slices.Contains([]string{"source", "session", "watermark"}, key) {
				if _, exists := headers[key]; exists || len(p.lines) > 0 {
					return p, fmt.Errorf("line %d has a repeated or late header", n)
				}
				headers[key] = strings.TrimSpace(value)
			}
			continue
		}
		var envelope struct {
			Type    string          `json:"type"`
			Payload json.RawMessage `json:"payload"`
		}
		if json.Unmarshal([]byte(text), &envelope) != nil || !slices.Contains(types, envelope.Type) {
			return p, fmt.Errorf("line %d is not a proposal envelope for its source", n)
		}
		var payload struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(envelope.Payload, &payload) != nil || payload.ID == "" {
			return p, fmt.Errorf("line %d has no payload identity", n)
		}
		key := envelope.Type + "\x00" + payload.ID
		if seen[key] {
			return p, fmt.Errorf("line %d repeats a proposal identity", n)
		}
		seen[key] = true
		hash, err := wire.Hash(envelope.Payload)
		if err != nil {
			return p, fmt.Errorf("line %d cannot be hashed", n)
		}
		p.lines = append(p.lines, line{typ: envelope.Type, id: payload.ID, payload: envelope.Payload, hash: hash})
	}
	if err := scan.Err(); err != nil {
		return p, fmt.Errorf("reading proposal lines: %w", err)
	}
	err := p.checkHeaders(headers, session, source)
	return p, err
}

func (p *Pending) checkHeaders(headers map[string]string, session, source string) error {
	if headers["source"] != source || headers["session"] != "session:"+session {
		return errors.New("proposal source or session header does not match its path")
	}
	if value, ok := headers["watermark"]; ok {
		w, err := strconv.ParseUint(value, 10, 64)
		if err != nil {
			return errors.New("proposal watermark is not an unsigned integer")
		}
		p.Watermark = &w
	}
	return nil
}

// Predict compares the file's actual lines with live facets of its source at W.
// It uses the same hash and prediction rule as both proposal builders.
func (p Pending) Predict(entries []anam.Entry, source string) (Counts, error) {
	live, err := liveIndex(entries, source)
	if err != nil {
		return Counts{}, err
	}
	var counts Counts
	for _, l := range p.lines {
		f, err := predict(l, live)
		if err != nil {
			return Counts{}, errors.New("anam payload cannot be compared with the proposal")
		}
		counts.add(f.Outcome)
	}
	return counts, nil
}

// liveIndex is the single ownership and ambiguity rule for builders and status.
func liveIndex(entries []anam.Entry, source string) (map[string]anam.Entry, error) {
	live := map[string]anam.Entry{}
	for _, e := range entries {
		if e.Source != source || !e.Live() {
			continue
		}
		var payload struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(e.Payload, &payload) != nil || payload.ID == "" {
			return nil, errors.New("anam returned a proposal fact without an identity")
		}
		key := e.Type + "\x00" + payload.ID
		if _, exists := live[key]; exists {
			return nil, errors.New("anam returned multiple live facets for one proposal identity")
		}
		live[key] = e
	}
	return live, nil
}

func predict(l line, live map[string]anam.Entry) (FactReport, error) {
	f := FactReport{Type: l.typ, ID: l.id, Hash: l.hash, Outcome: OutcomeNew}
	if e, ok := live[l.typ+"\x00"+l.id]; ok {
		f.Held = e.ContentHash
		if e.ContentHash == l.hash {
			f.Outcome = OutcomeUnchanged
		} else {
			f.Outcome = OutcomeSupersede
			var err error
			if f.Changes, err = diffPayloads(e.Payload, l.payload); err != nil {
				return FactReport{}, err
			}
		}
	}
	return f, nil
}

func (c *Counts) add(outcome string) {
	switch outcome {
	case OutcomeNew:
		c.New++
	case OutcomeSupersede:
		c.Supersede++
	case OutcomeUnchanged:
		c.Unchanged++
	}
}
