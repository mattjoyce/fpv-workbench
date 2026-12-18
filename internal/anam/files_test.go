package anam

import (
	"errors"
	"os"
	"slices"
	"testing"
)

func TestHoldings(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	seedSession(f)
	const upper = "ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789"
	f.add(typeBlackbox, "b3", "2026-01-01T23:05:00.000000000Z", "admitted",
		`{"id":"bblog:aa/1","file":{"path":"flights/2026-01-02-test/evidence/blackbox/btfl_001.bbl","sha256":"`+upper+`","bytes":5}}`)
	f.add(typeBlackbox, "b4", "2026-01-01T23:05:00.000000000Z", "superseded",
		`{"id":"bblog:old/1","file":{"path":"flights/x/old.bbl","sha256":"00"}}`)
	f.add(typeRecord, "r4", "2026-01-01T23:05:00.000000000Z", "admitted",
		`{"id":"rec:v","path":"flights/2026-01-02-test/evidence/video/VID00002.mov","sha256":"`+upper+`"}`)
	f.add(typeRadio, "x4", "2020-01-01T00:00:00.000000000Z", "admitted",
		`{"id":"txlog:far","at":"2020-01-01T11:00:00+11:00","file":{"path":"flights/far/RadioLogs/a.csv","sha256":"`+upper+`"}}`)
	f.add("media.video-quality", "q1", "2026-01-01T23:05:00.000000000Z", "admitted", `{"id":"vq:test"}`)
	f.add(typeFlight, "flight1", "2026-01-01T23:05:00.000000000Z", "admitted", `{"id":"flight:test"}`)
	f.bump = true // a write lands after every read; the holdings stay at the first W
	h, err := NewReader(f.client()).Holdings(t.Context(), sid)
	if err != nil {
		t.Fatal(err)
	}
	if h.W != 100 || !h.Session {
		t.Fatalf("W %d, session %v", h.W, h.Session)
	}
	for _, typ := range []string{"media.video-quality", typeFlight} {
		i := slices.IndexFunc(h.Entries, func(e Entry) bool { return e.Type == typ })
		if i < 0 || h.Entries[i].ContentHash == "" || h.Entries[i].Source == "" {
			t.Fatalf("proposal identity missing from holdings for %s", typ)
		}
	}
	got := map[string]FileFact{}
	for _, ff := range h.Files {
		got[ff.ID] = ff
	}
	if _, ok := got["bblog:old/1"]; ok {
		t.Fatal("a superseded fact was kept")
	}
	bb := got["bblog:aa/1"]
	if bb.Type != typeBlackbox || bb.Path != "flights/2026-01-02-test/evidence/blackbox/btfl_001.bbl" || bb.SHA256 != "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789" {
		t.Fatalf("%+v", bb)
	}
	if rec := got["rec:v"]; rec.Type != typeRecord || rec.Path != "flights/2026-01-02-test/evidence/video/VID00002.mov" || rec.SHA256 != bb.SHA256 {
		t.Fatalf("%+v", rec)
	}
	// A radio log far from the session in time is still read: the bytes decide.
	if far := got["txlog:far"]; far.Path != "flights/far/RadioLogs/a.csv" {
		t.Fatalf("%+v", far)
	}
	for _, q := range f.requests() {
		if q.Get("from") != "" {
			t.Fatal("a holdings read is windowed", q)
		}
	}
	types := []string{}
	for _, q := range f.requests() {
		types = append(types, q.Get("type"))
	}
	if !slices.Equal(types, []string{typeSession, typeBlackbox, typeRadio, typeRecord, "analysis.placement", "media.video-quality", typeFlight, typeEvent}) {
		t.Fatal(types)
	}

	other, err := NewReader(f.client()).Holdings(t.Context(), "session:unknown")
	if err != nil || other.Session || len(other.Files) != len(h.Files) {
		t.Fatal(other, err)
	}
}

func TestHoldingsTokenRefused(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	if err := os.WriteFile(f.token, []byte("not-the-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewReader(f.client()).Holdings(t.Context(), sid); !errors.Is(err, ErrTokenRefused) {
		t.Fatal(err)
	}
}

// Facets reads the live facets of the types asked, in that order, whole and at
// one W, and keeps each one's hash and source for the diff.
func TestFacetsAreTheLiveEntriesOfTheTypesAskedAtOneW(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	f.add(typeRadio, "x1", "2026-01-01T23:05:00.000000000Z", "admitted", `{"id":"txlog:a"}`)
	f.add(typeRadio, "x2", "2026-01-01T23:06:00.000000000Z", "superseded", `{"id":"txlog:old"}`)
	f.add(typeBlackbox, "b1", "2026-01-01T23:05:00.000000000Z", "endorsed", `{"id":"bblog:b/1"}`)
	f.add(typeRecord, "r1", "2026-01-01T23:05:00.000000000Z", "admitted", `{"id":"rec:c"}`)
	f.bump = true
	got, err := NewReader(f.client()).Facets(t.Context(), typeBlackbox, typeRadio)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, e := range got.Entries {
		ids = append(ids, e.Type+" "+string(e.Payload))
		if e.Source != "fpv-test" || e.ContentHash == "" {
			t.Errorf("%+v", e)
		}
	}
	if got.W != 100 || len(ids) != 2 || ids[0] != typeBlackbox+` {"id":"bblog:b/1"}` || ids[1] != typeRadio+` {"id":"txlog:a"}` {
		t.Fatal(got.W, ids)
	}
}
