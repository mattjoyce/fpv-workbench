package anam

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/session"
)

// The Anam types a session's facts come from.
const (
	typeSession  = "activity.session"
	typeFlight   = "activity.flight"
	typeEvent    = "activity.flight-event"
	typeRecord   = "media.recording"
	typeBlackbox = "activity.flight.betaflight"
	typeRadio    = "activity.flight.edgetx"
	typeFinding  = "record.finding"
)

// radioSlack widens the session's span when looking for radio logs, as the legacy
// explorer did: a log may start before the session fact or end after it.
const radioSlack = 10 * time.Minute

// Reader implements session.Reader over a live Anam.
type Reader struct{ c *Client }

var _ session.Reader = (*Reader)(nil)

// NewReader returns a reader that makes its calls through c.
func NewReader(c *Client) *Reader { return &Reader{c} }

// ReadSnapshot reads what Anam holds for one session at a single watermark. The
// first answer fixes W and every later read is made at it. A session Anam does
// not hold yet is an empty snapshot at W, not an error.
//
// The facts are the session, its flights, their events, the recordings and
// blackbox logs the flights name, the radio logs near the session in time, and the
// findings about the session or a flight. Only live facets are kept, the
// admitted and the endorsed. Facts come in that order, each type in the order
// Anam served it.
func (r *Reader) ReadSnapshot(ctx context.Context, sessionID string) (session.Snapshot, error) {
	rd := &read{c: r.c}
	found, err := rd.join(ctx, sessionID)
	if err != nil {
		return session.Snapshot{}, err
	}
	facts := make([]session.Fact, len(found))
	for i, e := range found {
		facts[i] = session.Fact{Type: e.Type, Payload: string(e.Payload)}
	}
	return session.NewSnapshot(sessionID, rd.w, facts), nil
}

// The parts of each payload the join reads. Everything else is left alone.
type (
	sessionPayload struct {
		ID      string `json:"id"`
		At      string `json:"at"`
		EndedAt string `json:"ended_at"`
	}
	flightPayload struct {
		ID         string `json:"id"`
		SessionID  string `json:"session_id"`
		Recordings []struct {
			RecordingID string `json:"recording_id"`
		} `json:"recordings"`
		Arms []struct {
			LogID string `json:"log_id"`
		} `json:"arms"`
	}
	eventPayload struct {
		FlightID string `json:"flight_id"`
	}
	recordingPayload struct {
		ID        string `json:"id"`
		SessionID string `json:"session_id"`
	}
	logPayload struct {
		ID string `json:"id"`
	}
	radioPayload struct {
		At      string `json:"at"`
		Context string `json:"context"`
	}
	findingPayload struct {
		About []string `json:"about"`
	}
)

// item is a live entry with the part of its payload the join reads.
type item[T any] struct {
	e Entry
	p T
}

// live reads one type in win and keeps the live entries, decoded.
func live[T any](ctx context.Context, rd *read, typ string, win window) ([]item[T], error) {
	all, err := rd.entries(ctx, typ, win)
	if err != nil {
		return nil, err
	}
	var out []item[T]
	for _, e := range all {
		if e.Type != typ {
			// The type the answer names is not quoted: it is text from an answer
			// to a call that carried the token.
			return nil, unexpected("GET /v1/timeline", "asked for %s, got an entry of another type", typ)
		}
		if !e.Live() {
			continue
		}
		var p T
		if err := json.Unmarshal(e.Payload, &p); err != nil {
			return nil, unexpected("GET /v1/timeline", "a %s payload is not a JSON object", typ)
		}
		out = append(out, item[T]{e, p})
	}
	return out, nil
}

func entriesOf[T any](items []item[T], keep func(T) bool) []Entry {
	var out []Entry
	for _, it := range items {
		if keep(it.p) {
			out = append(out, it.e)
		}
	}
	return out
}

// join is the session's facts at one watermark.
func (rd *read) join(ctx context.Context, sid string) ([]Entry, error) {
	sessions, err := live[sessionPayload](ctx, rd, typeSession, window{})
	if err != nil {
		return nil, err
	}
	var own []Entry
	var span sessionPayload
	for _, it := range sessions {
		if it.p.ID == sid {
			own, span = []Entry{it.e}, it.p
			break
		}
	}
	if own == nil {
		return nil, nil
	}
	flights, err := live[flightPayload](ctx, rd, typeFlight, window{})
	if err != nil {
		return nil, err
	}
	mine := entriesOf(flights, func(p flightPayload) bool { return p.SessionID == sid })
	ids := linked(flights, sid)
	out := slices.Concat(own, mine)
	for _, step := range []func() ([]Entry, error){
		func() ([]Entry, error) { return rd.events(ctx, ids.flights) },
		func() ([]Entry, error) { return rd.recordings(ctx, sid, ids.recordings) },
		func() ([]Entry, error) { return rd.blackbox(ctx, ids.logs) },
		func() ([]Entry, error) { return rd.radio(ctx, span) },
		func() ([]Entry, error) { return rd.findings(ctx, sid, ids.flights) },
	} {
		more, err := step()
		if err != nil {
			return nil, err
		}
		out = append(out, more...)
	}
	return out, nil
}

// links are the ids the session's flights name.
type links struct{ flights, recordings, logs map[string]bool }

func linked(flights []item[flightPayload], sid string) links {
	l := links{map[string]bool{}, map[string]bool{}, map[string]bool{}}
	for _, it := range flights {
		if it.p.SessionID != sid {
			continue
		}
		l.flights[it.p.ID] = true
		for _, r := range it.p.Recordings {
			l.recordings[r.RecordingID] = true
		}
		for _, a := range it.p.Arms {
			l.logs[a.LogID] = true
		}
	}
	return l
}

func (rd *read) events(ctx context.Context, flights map[string]bool) ([]Entry, error) {
	events, err := live[eventPayload](ctx, rd, typeEvent, window{})
	return entriesOf(events, func(p eventPayload) bool { return flights[p.FlightID] }), err
}

func (rd *read) recordings(ctx context.Context, sid string, named map[string]bool) ([]Entry, error) {
	recs, err := live[recordingPayload](ctx, rd, typeRecord, window{})
	return entriesOf(recs, func(p recordingPayload) bool { return p.SessionID == sid || named[p.ID] }), err
}

func (rd *read) blackbox(ctx context.Context, named map[string]bool) ([]Entry, error) {
	logs, err := live[logPayload](ctx, rd, typeBlackbox, window{})
	return entriesOf(logs, func(p logPayload) bool { return named[p.ID] }), err
}

func (rd *read) findings(ctx context.Context, sid string, flights map[string]bool) ([]Entry, error) {
	found, err := live[findingPayload](ctx, rd, typeFinding, window{})
	return entriesOf(found, func(p findingPayload) bool {
		for _, a := range p.About {
			if a == sid || flights[a] {
				return true
			}
		}
		return false
	}), err
}

// radio reads the radio logs near the session in time, flight logs only. The read
// is windowed, since a radio log has no link to a session but its time.
func (rd *read) radio(ctx context.Context, s sessionPayload) ([]Entry, error) {
	start, err := time.Parse(time.RFC3339Nano, s.At)
	if err != nil {
		return nil, unexpected("GET /v1/timeline", "the session has no usable at time")
	}
	end := start
	if s.EndedAt != "" {
		if end, err = time.Parse(time.RFC3339Nano, s.EndedAt); err != nil {
			return nil, unexpected("GET /v1/timeline", "the session has no usable ended_at time")
		}
	}
	from, to := start.Add(-radioSlack), end.Add(radioSlack)
	logs, err := live[radioPayload](ctx, rd, typeRadio, window{from.Truncate(time.Second), to.Truncate(time.Second).Add(time.Second)})
	if err != nil {
		return nil, err
	}
	return entriesOf(logs, func(p radioPayload) bool {
		at, err := time.Parse(time.RFC3339Nano, p.At)
		return err == nil && !at.Before(from) && !at.After(to) && (p.Context == "" || p.Context == "flight")
	}), nil
}

// Facets are the live facets of some types, read at one watermark.
type Facets struct {
	W uint64
	// Entries lists the types in the order asked, each in the order Anam served
	// it. An entry keeps its facet id, source, content hash and payload as Anam
	// has them, so a caller can say which fact a proposal would supersede.
	Entries []Entry
}

// Facets reads every live facet of the given types, of any session, following
// every page, so the list is whole or the call fails.
func (r *Reader) Facets(ctx context.Context, types ...string) (Facets, error) {
	return r.facets(ctx, &read{c: r.c}, types...)
}

// FacetsAt reads a complete snapshot at W. W zero is empty, since the API
// interprets w=0 as head.
func (r *Reader) FacetsAt(ctx context.Context, w uint64, types ...string) (Facets, error) {
	if w == 0 {
		return Facets{}, nil
	}
	return r.facets(ctx, &read{c: r.c, w: w, pinned: true}, types...)
}

func (r *Reader) facets(ctx context.Context, rd *read, types ...string) (Facets, error) {
	var out Facets
	for _, typ := range types {
		all, err := rd.entries(ctx, typ, window{})
		if err != nil {
			return Facets{}, err
		}
		for _, e := range all {
			if e.Type != typ {
				return Facets{}, unexpected("GET /v1/timeline", "asked for %s, got an entry of another type", typ)
			}
			if e.Live() {
				out.Entries = append(out.Entries, e)
			}
		}
	}
	out.W = rd.w
	return out, nil
}
