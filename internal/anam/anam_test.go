package anam

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/session"
)

const sid = "session:2026-01-02-test"

// session fixtures use times in +11:00, and the fake serves fact times in UTC.
func seedSession(f *fake) {
	f.add(typeSession, "s1", "2026-01-01T23:00:00.000000000Z", "admitted", `{"id":"`+sid+`","at":"2026-01-02T10:00:00+11:00","ended_at":"2026-01-02T10:30:00+11:00","future_field":true}`)
	f.add(typeSession, "s2", "2025-06-01T00:00:00.000000000Z", "admitted", `{"id":"session:other","at":"2025-06-01T10:00:00+11:00"}`)
	f.add(typeFlight, "f1", "2026-01-01T23:05:00.000000000Z", "admitted", `{"id":"flight:one","session_id":"`+sid+`","recordings":[{"recording_id":"rec:a"}],"arms":[{"log_id":"bblog:x/1"}],"gap":5.0}`)
	f.add(typeFlight, "f2", "2026-01-01T23:15:00.000000000Z", "admitted", `{"id":"flight:two","session_id":"`+sid+`"}`)
	f.add(typeFlight, "f3", "2025-06-01T00:05:00.000000000Z", "admitted", `{"id":"flight:far","session_id":"session:other"}`)
	f.add(typeEvent, "e1", "2026-01-01T23:06:00.000000000Z", "admitted", `{"id":"event:one","flight_id":"flight:one"}`)
	f.add(typeEvent, "e2", "2025-06-01T00:06:00.000000000Z", "admitted", `{"id":"event:far","flight_id":"flight:far"}`)
	f.add(typeEvent, "e3", "2026-01-01T23:16:00.000000000Z", "endorsed", `{"id":"event:two","flight_id":"flight:two"}`)
	f.add(typeEvent, "e4", "2026-01-01T23:07:00.000000000Z", "superseded", `{"id":"event:old","flight_id":"flight:one"}`)
	f.add(typeEvent, "e5", "2026-01-01T23:08:00.000000000Z", "retracted", `{"id":"event:odd","flight_id":"flight:one"}`)
	f.add(typeRecord, "r1", "2026-01-01T23:05:00.000000000Z", "admitted", `{"id":"rec:a","session_id":""}`)
	f.add(typeRecord, "r2", "2026-01-01T23:10:00.000000000Z", "admitted", `{"id":"rec:b","session_id":"`+sid+`"}`)
	f.add(typeRecord, "r3", "2025-06-01T00:10:00.000000000Z", "admitted", `{"id":"rec:c","session_id":"session:other"}`)
	f.add(typeBlackbox, "b1", "2026-01-01T23:05:00.000000000Z", "admitted", `{"id":"bblog:x/1"}`)
	f.add(typeBlackbox, "b2", "2026-01-01T23:05:00.000000000Z", "admitted", `{"id":"bblog:y/1"}`)
	f.add(typeRadio, "x1", "2026-01-01T23:05:00.000000000Z", "admitted", `{"id":"txlog:one","at":"2026-01-02T10:05:00+11:00","context":"flight"}`)
	f.add(typeRadio, "x2", "2026-01-01T23:06:00.000000000Z", "admitted", `{"id":"txlog:bench","at":"2026-01-02T10:06:00+11:00","context":"bench"}`)
	f.add(typeRadio, "x3", "2026-01-02T04:00:00.000000000Z", "admitted", `{"id":"txlog:late","at":"2026-01-02T15:00:00+11:00"}`)
	f.add(typeFinding, "n1", "2026-01-02T01:00:00.000000000Z", "admitted", `{"id":"finding:s","about":["`+sid+`"]}`)
	f.add(typeFinding, "n2", "2026-01-02T01:00:00.000000000Z", "admitted", `{"id":"finding:f","about":["flight:two"]}`)
	f.add(typeFinding, "n3", "2026-01-02T01:00:00.000000000Z", "admitted", `{"id":"finding:far","about":["flight:far"]}`)
}

func ids(t *testing.T, s session.Snapshot) []string {
	t.Helper()
	var out []string
	for _, fact := range s.Facts() {
		var p struct{ ID string }
		if err := json.Unmarshal([]byte(fact.Payload), &p); err != nil {
			t.Fatal(err)
		}
		out = append(out, p.ID)
	}
	return out
}

func TestReadSnapshot(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	seedSession(f)
	snap, err := NewReader(f.client()).ReadSnapshot(t.Context(), sid)
	if err != nil {
		t.Fatal(err)
	}
	if w, ok := snap.Watermark(); !ok || w != 100 {
		t.Fatal(w, ok)
	}
	want := []string{sid, "flight:one", "flight:two", "event:one", "event:two", "rec:a", "rec:b", "bblog:x/1", "txlog:one", "finding:s", "finding:f"}
	if got := ids(t, snap); !slices.Equal(got, want) {
		t.Fatalf("facts\n got %v\nwant %v", got, want)
	}
	facts := snap.Facts()
	if facts[0].Type != typeSession || !strings.Contains(facts[0].Payload, `"future_field":true`) || !strings.Contains(facts[2-1].Payload, `"gap":5.0`) {
		t.Fatal("payload changed", facts[0], facts[1])
	}
	for _, auth := range f.auths {
		if auth != "Bearer "+testToken {
			t.Fatal("wrong authorization", auth)
		}
	}
	for _, q := range f.requests() {
		if q.Get("zone") != "UTC" || q.Get("type") == "" {
			t.Fatal("query", q)
		}
	}
}

func TestSessionNotOnAnam(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	seedSession(f)
	snap, err := NewReader(f.client()).ReadSnapshot(t.Context(), "session:unknown")
	if w, ok := snap.Watermark(); err != nil || !ok || w != 100 || len(snap.Facts()) != 0 {
		t.Fatal(snap, err)
	}
}

func TestEmptyRecordAtWZero(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	f.head = 0
	snap, err := NewReader(f.client()).ReadSnapshot(t.Context(), sid)
	if w, ok := snap.Watermark(); err != nil || !ok || w != 0 {
		t.Fatal(snap, err)
	}
}

func TestWatermarkPinnedAcrossReads(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	seedSession(f)
	f.bump = true // a write lands after every read
	snap, err := NewReader(f.client()).ReadSnapshot(t.Context(), sid)
	if err != nil {
		t.Fatal(err)
	}
	if w, _ := snap.Watermark(); w != 100 {
		t.Fatal("snapshot not at the first W", w)
	}
	qs := f.requests()
	if len(qs) < 6 || qs[0].Get("w") != "" {
		t.Fatalf("the first read names no W: %v", qs[0])
	}
	for _, q := range qs[1:] {
		if q.Get("w") != "100" {
			t.Fatalf("a later read is not pinned: %v", q)
		}
	}
}

func TestDaemonIgnoringWIsRefused(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	seedSession(f)
	f.bump, f.ignoreW = true, true
	_, err := NewReader(f.client()).ReadSnapshot(t.Context(), sid)
	if !errors.Is(err, ErrUnexpected) || !strings.Contains(err.Error(), "W") {
		t.Fatal(err)
	}
}

func spread(f *fake, n int) {
	for i := range n {
		at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(i) * 72 * time.Hour).Format("2006-01-02T15:04:05.000000000Z")
		f.add(typeFlight, fmt.Sprint(i), at, "admitted", fmt.Sprintf(`{"id":"flight:%d","session_id":"other"}`, i))
	}
}

func TestSplitsWindowOn413(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	f.limit = 3
	spread(f, 9)
	rd := &read{c: f.client()}
	got, err := rd.entries(t.Context(), typeFlight, window{})
	if err != nil || len(got) != 9 {
		t.Fatal(len(got), err)
	}
	var splits int
	for _, q := range f.requests() {
		if q.Get("from") != "" {
			splits++
			if q.Get("to") == "" {
				t.Fatal("a split read has no end", q)
			}
		}
	}
	if splits < 4 {
		t.Fatal("expected the window to be split", splits)
	}
	for i, e := range got { // fact-time order survives the splits
		if e.FacetID != fmt.Sprintf("facet-%d", i) {
			t.Fatal("order", i, e.FacetID)
		}
	}
	if w := rd.w; w != 100 {
		t.Fatal(w)
	}
}

func TestSplitFailsAtMinimumSpan(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	f.limit = 2
	for i := range 4 { // four facets at one instant cannot be told apart by time
		f.add(typeFlight, fmt.Sprint(i), "2026-01-01T00:00:00.000000000Z", "admitted", `{"id":"x"}`)
	}
	_, err := (&read{c: f.client()}).entries(t.Context(), typeFlight, window{})
	if !errors.Is(err, ErrTooLarge) {
		t.Fatal(err)
	}
}

func TestSingleFacetOverTheBoundFails(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	f.override = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/v1/timeline" {
			return false
		}
		writeJSON(w, 413, map[string]any{"error": "x", "code": "result_too_large", "too_large": map[string]any{"matched": 1, "bytes": 9, "max_bytes": 5, "facet_id": "facet-1"}})
		return true
	}
	_, err := (&read{c: f.client()}).entries(t.Context(), typeFlight, window{})
	var e *Error
	if !errors.Is(err, ErrTooLarge) || !errors.As(err, &e) || e.Status != 413 {
		t.Fatal(err)
	}
}

func TestSplitThatLosesAFactFails(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	f.limit = 3
	f.lie = 1 // Anam counts one more than the halves hold: a fact fell outside the window
	spread(f, 9)
	_, err := (&read{c: f.client()}).entries(t.Context(), typeFlight, window{})
	if !errors.Is(err, ErrUnexpected) || !strings.Contains(err.Error(), "counted") {
		t.Fatal(err)
	}
}

// paged makes a token that records its reads: the timeline answers with a receipt
// and its first page, and the rest come from the receipt route.
func paged(f *fake, total int, pageSize int, broken func(cursor string) bool) {
	entry := func(i int) Entry {
		return Entry{FacetID: fmt.Sprint("facet-", i), Type: typeFlight, FactTime: "2026-01-01T00:00:00.000000000Z", Status: "admitted", Payload: json.RawMessage(fmt.Sprintf(`{"id":"flight:%d","session_id":"p"}`, i))}
	}
	pageAt := func(off int) (es []Entry, pg map[string]any) {
		end := min(off+pageSize, total)
		for i := off; i < end; i++ {
			es = append(es, entry(i))
		}
		pg = map[string]any{"offset": off, "returned_count": len(es), "total_count": total}
		if end < total {
			pg["next_cursor"] = fmt.Sprint("cursor-", end)
		}
		return es, pg
	}
	f.override = func(w http.ResponseWriter, r *http.Request) bool {
		switch r.URL.Path {
		case "/v1/timeline":
			es, pg := pageAt(0)
			writeJSON(w, 200, map[string]any{"w": 100, "shown": total, "entries": es, "receipt_hash": testReceipt, "receipt": map[string]any{"principal": "reader"}, "page": pg})
		case "/v1/receipts/" + testReceipt:
			c := r.URL.Query().Get("cursor")
			if broken != nil && broken(c) {
				writeJSON(w, 400, map[string]any{"error": "cursor invalid: offset is outside the receipt", "code": "cursor_invalid"})
				return true
			}
			var off int
			_, _ = fmt.Sscanf(c, "cursor-%d", &off)
			es, pg := pageAt(off)
			writeJSON(w, 200, map[string]any{"hash": testReceipt, "entries": es, "page": pg})
		default:
			return false
		}
		return true
	}
}

// testReceipt is a receipt hash in the shape Anam's contract gives one.
var testReceipt = "sha256:" + strings.Repeat("0a", 32)

// A receipt hash comes from an answer to a call that carried the token and goes
// into the next request's path. One that is not a hash is refused before any
// request, and a failing receipt request names its route, never the hash.
func TestAReceiptHashIsNeverQuoted(t *testing.T) {
	t.Parallel()
	// The credential here has a hash's shape, so it passes the check and is
	// sent; the error must still not hold it.
	hashToken := "sha256:" + strings.Repeat("5e", 32)
	for _, tc := range []struct {
		token string
		sent  bool
	}{{testToken, false}, {hashToken, true}} {
		f := newFake(t)
		if err := os.WriteFile(f.token, []byte(tc.token+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		var receipts atomic.Int32
		f.override = func(w http.ResponseWriter, r *http.Request) bool {
			echo := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			switch {
			case r.URL.Path == "/v1/timeline":
				es := []Entry{{FacetID: "f0", Type: typeFlight, Status: "admitted", Payload: json.RawMessage(`{}`)}}
				pg := map[string]any{"offset": 0, "returned_count": 1, "total_count": 2, "next_cursor": "c1"}
				writeJSON(w, 200, map[string]any{"w": 100, "entries": es, "receipt_hash": echo, "page": pg})
			case strings.HasPrefix(r.URL.Path, "/v1/receipts/"):
				receipts.Add(1)
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": echo})
			default:
				return false
			}
			return true
		}
		_, err := (&read{c: f.client()}).entries(t.Context(), typeFlight, window{})
		var e *Error
		if !errors.As(err, &e) || e.Op != "GET /v1/receipts/{hash}" || strings.Contains(err.Error(), tc.token) {
			t.Fatalf("%v", err)
		}
		if sent := receipts.Load() > 0; sent != tc.sent {
			t.Fatalf("receipt request sent %v, want %v: %v", sent, tc.sent, err)
		}
	}
}

func TestFollowsNextCursor(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	paged(f, 7, 3, nil)
	got, err := (&read{c: f.client()}).entries(t.Context(), typeFlight, window{})
	if err != nil || len(got) != 7 || got[6].FacetID != "facet-6" {
		t.Fatal(len(got), err)
	}
}

func TestBrokenCursorIsAnError(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	paged(f, 7, 3, func(c string) bool { return c == "cursor-6" })
	got, err := (&read{c: f.client()}).entries(t.Context(), typeFlight, window{})
	var e *Error
	if !errors.As(err, &e) || e.Code != "cursor_invalid" || !errors.Is(err, ErrUnexpected) || got != nil {
		t.Fatal(got, err)
	}
}

func TestShortPagedListIsAnError(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	paged(f, 7, 3, nil)
	inner := f.override
	f.override = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/v1/receipts/"+testReceipt && r.URL.Query().Get("cursor") == "cursor-3" {
			// the last page is missing: the walk ends early with no cursor
			writeJSON(w, 200, map[string]any{"hash": testReceipt, "entries": []Entry{{FacetID: "a", Type: typeFlight, Payload: json.RawMessage(`{}`)}, {FacetID: "b", Type: typeFlight, Payload: json.RawMessage(`{}`)}, {FacetID: "c", Type: typeFlight, Payload: json.RawMessage(`{}`)}}, "page": map[string]any{"offset": 3, "returned_count": 3, "total_count": 7}})
			return true
		}
		return inner(w, r)
	}
	_, err := (&read{c: f.client()}).entries(t.Context(), typeFlight, window{})
	if !errors.Is(err, ErrUnexpected) || !strings.Contains(err.Error(), "hold 6 entries") {
		t.Fatal(err)
	}
}

func TestCursorWithoutReceiptIsAnError(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	f.override = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/v1/timeline" {
			return false
		}
		writeJSON(w, 200, map[string]any{"w": 1, "entries": []Entry{{Type: typeFlight, Payload: json.RawMessage(`{}`)}}, "page": map[string]any{"offset": 0, "returned_count": 1, "total_count": 5, "next_cursor": "x"}})
		return true
	}
	_, err := (&read{c: f.client()}).entries(t.Context(), typeFlight, window{})
	if !errors.Is(err, ErrUnexpected) {
		t.Fatal(err)
	}
}

func TestTokenRefused(t *testing.T) {
	t.Parallel()
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		f := newFake(t)
		f.override = func(w http.ResponseWriter, r *http.Request) bool {
			writeJSON(w, status, map[string]string{"error": "bad token " + testToken}) // a server that echoes
			return true
		}
		_, err := f.client().Status(t.Context())
		if !errors.Is(err, ErrTokenRefused) {
			t.Fatal(status, err)
		}
		if strings.Contains(err.Error(), testToken) {
			t.Fatal("the error holds the token")
		}
	}
}

func TestTokenMissing(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	dir := t.TempDir()
	for name, content := range map[string]*string{"absent": nil, "empty": ptr(" \n"), "multi": ptr("a\nb")} {
		path := filepath.Join(dir, name+".token")
		if content != nil {
			if err := os.WriteFile(path, []byte(*content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		c, err := New(f.srv.URL, path, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		before := len(f.auths)
		_, err = c.Status(t.Context())
		if !errors.Is(err, ErrTokenMissing) || !strings.Contains(err.Error(), name+".token") || strings.Contains(err.Error(), dir) {
			t.Fatal(name, err)
		}
		if len(f.auths) != before {
			t.Fatal("a call went out with no token")
		}
		if c.Health(t.Context()) != nil {
			t.Fatal("health needs no token")
		}
	}
}

func ptr(s string) *string { return &s }

func TestNotAnswering(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	c := f.client()
	f.srv.Close()
	for _, call := range []func() error{
		func() error { return c.Health(t.Context()) },
		func() error { _, err := c.Status(t.Context()); return err },
	} {
		if err := call(); !errors.Is(err, ErrNotAnswering) || strings.Contains(err.Error(), "http://") {
			t.Fatal(err)
		}
	}
}

func TestServiceUnavailableIsNotAnswering(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	f.override = func(w http.ResponseWriter, r *http.Request) bool {
		http.Error(w, "not ready", http.StatusServiceUnavailable)
		return true
	}
	if err := f.client().Health(t.Context()); !errors.Is(err, ErrNotAnswering) {
		t.Fatal(err)
	}
}

// A handler in front of Anam that echoes the request puts the Authorization
// header in its answer. No error built from an answer to a call that carried
// the token quotes that answer; a code Anam names is kept.
func TestAnErrorNeverQuotesAnAuthenticatedAnswer(t *testing.T) {
	t.Parallel()
	for _, status := range []int{http.StatusServiceUnavailable, http.StatusBadGateway, http.StatusInternalServerError, http.StatusBadRequest} {
		f := newFake(t)
		f.override = func(w http.ResponseWriter, r *http.Request) bool {
			echo := r.Header.Get("Authorization")
			writeJSON(w, status, map[string]string{"error": "upstream said " + echo, "code": echo})
			return true
		}
		_, err := f.client().Status(t.Context())
		var e *Error
		if !errors.As(err, &e) || e.Status != status || e.Code != "" || strings.Contains(err.Error(), testToken) || strings.Contains(fmt.Sprintf("%+v", e), testToken) {
			t.Fatalf("HTTP %d: %v", status, err)
		}
	}
	// Anam's own code survives.
	f := newFake(t)
	f.override = func(w http.ResponseWriter, r *http.Request) bool {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": r.Header.Get("Authorization"), "code": "cursor_invalid"})
		return true
	}
	if _, err := f.client().Status(t.Context()); !strings.HasSuffix(err.Error(), ": cursor_invalid") || strings.Contains(err.Error(), testToken) {
		t.Fatal(err)
	}
	// An entry whose type echoes the header is not quoted either.
	f = newFake(t)
	f.override = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/v1/timeline" {
			return false
		}
		entry := map[string]any{"facet_id": "f1", "type": r.Header.Get("Authorization"), "status": "admitted", "payload": map[string]any{}}
		writeJSON(w, http.StatusOK, map[string]any{"w": 100, "entries": []any{entry}})
		return true
	}
	if _, err := NewReader(f.client()).Holdings(t.Context(), "session:x"); err == nil || strings.Contains(err.Error(), testToken) {
		t.Fatal(err)
	}
	// /healthz carries no token, so its text may be shown.
	f = newFake(t)
	f.override = func(w http.ResponseWriter, r *http.Request) bool {
		http.Error(w, "ledger unreadable", http.StatusServiceUnavailable)
		return true
	}
	if err := f.client().Health(t.Context()); !strings.Contains(err.Error(), "ledger unreadable") {
		t.Fatal(err)
	}
}

// A good answer is handed back as it is: classify does not read a page of up
// to 32 MiB for an error it would drop. AllocsPerRun reads the process's
// allocation count, so this test does not run in parallel.
func TestASuccessIsNotScannedForAnError(t *testing.T) {
	page := bytes.Repeat([]byte("x "), 2<<20)
	allocs := testing.AllocsPerRun(5, func() {
		if r, err := classify("GET /v1/timeline", http.StatusOK, page, true); err != nil || len(r.body) != len(page) {
			t.Fatal(err)
		}
	})
	if allocs != 0 {
		t.Fatalf("a 4 MiB success made %v allocations", allocs)
	}
}

func TestTimeout(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	f.override = func(w http.ResponseWriter, r *http.Request) bool {
		f.mu.Unlock()
		defer f.mu.Lock()
		select {
		case <-release:
		case <-r.Context().Done():
		}
		return true
	}
	c := f.client()
	c.timeout, c.margin = 50*time.Millisecond, 50*time.Millisecond
	start := time.Now()
	_, err := c.Status(t.Context())
	if !errors.Is(err, ErrNotAnswering) || !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 2*time.Second {
		t.Fatal(err, time.Since(start))
	}
}

func TestCancelledContextIsNotAnAnamFailure(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := f.client().Status(ctx); !errors.Is(err, context.Canceled) || errors.Is(err, ErrNotAnswering) {
		t.Fatal(err)
	}
}

func TestRedirectRefused(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("Authorization") != "" {
			t.Error("the token followed a redirect")
		}
	}))
	t.Cleanup(elsewhere.Close)
	f := newFake(t)
	f.override = func(w http.ResponseWriter, r *http.Request) bool {
		http.Redirect(w, r, elsewhere.URL+"/v1/status", http.StatusFound)
		return true
	}
	for _, call := range []func(*Client) error{
		func(c *Client) error { return c.Health(t.Context()) },
		func(c *Client) error { _, err := c.Status(t.Context()); return err },
	} {
		err := call(f.client())
		var e *Error
		if !errors.Is(err, ErrUnexpected) || !errors.As(err, &e) || e.Status != http.StatusFound {
			t.Fatal(err)
		}
	}
	if hits.Load() != 0 {
		t.Fatal("a redirect was followed")
	}
}

func TestNoProxy(t *testing.T) {
	t.Parallel()
	tr, ok := f0(t).http.Transport.(*http.Transport)
	if !ok || tr.Proxy != nil {
		t.Fatal("the client may use a proxy")
	}
}

func f0(t *testing.T) *Client {
	t.Helper()
	c, err := New("http://127.0.0.1:1", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestMalformedAnswers(t *testing.T) {
	t.Parallel()
	for name, body := range map[string]string{"cut": `{"w":1,"entries":[`, "html": "<html>", "wrong shape": `{"w":"one"}`, "no w": `{"entries":[]}`} {
		f := newFake(t)
		f.override = func(w http.ResponseWriter, r *http.Request) bool {
			_, _ = w.Write([]byte(body))
			return true
		}
		if _, err := (&read{c: f.client()}).entries(t.Context(), typeFlight, window{}); !errors.Is(err, ErrUnexpected) {
			t.Fatal(name, err)
		}
		if _, err := f.client().Status(t.Context()); name != "no w" && !errors.Is(err, ErrUnexpected) {
			t.Fatal(name, err)
		}
	}
	f := newFake(t)
	f.override = func(w http.ResponseWriter, r *http.Request) bool {
		_, _ = w.Write([]byte("not-ready"))
		return true
	}
	if err := f.client().Health(t.Context()); !errors.Is(err, ErrUnexpected) {
		t.Fatal(err)
	}
}

func TestLiveStatusesOnly(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	for i, status := range []string{"admitted", "endorsed", "superseded", "tombstoned", "rejected", "retracted", "", "ADMITTED", "made-up"} {
		f.add(typeSession, fmt.Sprint(i), "2026-01-01T00:00:00.000000000Z", status, fmt.Sprintf(`{"id":"%s","at":"2026-01-01T00:00:00Z"}`, sid))
	}
	f.add(typeSession, "z", "2026-01-01T00:00:00.000000000Z", "admitted", `{"id":"session:z"}`)
	rd := &read{c: f.client()}
	all, err := rd.entries(t.Context(), typeSession, window{})
	if err != nil {
		t.Fatal(err)
	}
	var kept []string
	for _, e := range all {
		if e.Live() {
			kept = append(kept, e.Status)
		}
	}
	if !slices.Equal(kept, []string{"admitted", "endorsed", "admitted"}) {
		t.Fatal(kept)
	}
}

func TestStatusDefinitionsAndDefinition(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	f.override = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("Authorization") != "Bearer "+testToken {
			return false
		}
		switch r.URL.Path {
		case "/v1/definitions":
			writeJSON(w, 200, map[string]any{"definitions": []map[string]any{{"type": "activity.flight-event", "origin": "registered", "current": 2, "versions": []int{1, 2}, "new": "field"}}})
		case "/v1/definitions/activity.flight-event":
			_, _ = w.Write([]byte(`{"meta":{"facet_type":"activity.flight-event","definition_version":2},"schema":{"type":"object","properties":{"id":{"type":"string"}}},"handling":{"guidance":"x"}}`))
		default:
			return false
		}
		return true
	}
	c := f.client()
	st, err := c.Status(t.Context())
	if err != nil || st.W != 100 || st.Version != "v0.1-test" || len(st.Sources) != 1 {
		t.Fatal(st, err)
	}
	list, err := c.Definitions(t.Context())
	if err != nil || len(list) != 1 || list[0].Current != 2 || !slices.Equal(list[0].Versions, []int{1, 2}) {
		t.Fatal(list, err)
	}
	d, err := c.Definition(t.Context(), "activity.flight-event")
	if err != nil || d.Version != 2 || !strings.Contains(string(d.Schema), `"properties"`) || !strings.Contains(string(d.Raw), "guidance") {
		t.Fatal(d, err)
	}
	var e *Error
	if _, err := c.Definition(t.Context(), "no.such-type"); !errors.As(err, &e) || e.Status != 404 || !errors.Is(err, ErrUnexpected) {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "a/b", "a b", "a?b"} {
		if _, err := c.Definition(t.Context(), bad); !errors.Is(err, ErrUnexpected) {
			t.Fatal(bad, err)
		}
	}
}

// A manifest as Anam publishes it keeps its version under meta. The repository's
// copies of analysis.placement are the shape the reader must take: version 1 as
// cut from the live daemon, and the draft of version 2. Reading the version from
// the top of the document gave every type version 0 (review 3.3, A4).
func TestDefinitionVersionIsReadFromMetaOfARealManifest(t *testing.T) {
	t.Parallel()
	for path, want := range map[string]int{
		"../../definitions/history/analysis.placement.v1.json": 1,
		"../../definitions/analysis.placement.json":            2,
	} {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		f := newFake(t)
		f.override = func(w http.ResponseWriter, r *http.Request) bool {
			if r.URL.Path != "/v1/definitions/analysis.placement" {
				return false
			}
			_, _ = w.Write(raw)
			return true
		}
		d, err := f.client().Definition(t.Context(), "analysis.placement")
		if err != nil || d.Version != want || d.Type != "analysis.placement" || !strings.Contains(string(d.Schema), `"required"`) {
			t.Fatal(path, d.Version, err)
		}
	}
}

// A manifest with no version is refused, never read as version 0.
func TestDefinitionWithoutAVersionIsRefused(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	f.override = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/v1/definitions/x.y" {
			return false
		}
		_, _ = w.Write([]byte(`{"definition_version":3,"meta":{"facet_type":"x.y"},"schema":{}}`))
		return true
	}
	if _, err := f.client().Definition(t.Context(), "x.y"); !errors.Is(err, ErrUnexpected) {
		t.Fatal(err)
	}
}

func TestInvalidURL(t *testing.T) {
	t.Parallel()
	for _, u := range []string{"", "ftp://x", "http://", "http://user:pw@host:1", "not a url"} {
		if _, err := New(u, "", 0); err == nil || strings.Contains(err.Error(), "pw") {
			t.Fatal(u, err)
		}
	}
}

// The fixture the session tests use is cut like a real answer.
func TestSessionFixtureIsShapedLikeAnAnswer(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../session/testdata/timeline.json")
	if err != nil {
		t.Fatal(err)
	}
	var a struct {
		answer
		Canonical string
		Versions  map[string]int
	}
	if err := json.Unmarshal(raw, &a); err != nil || a.W == nil || len(a.Entries) == 0 || a.Canonical == "" {
		t.Fatal(a, err)
	}
	statuses := []string{"admitted", "endorsed", "superseded", "tombstoned", "rejected"}
	for _, e := range a.Entries {
		if e.FacetID == "" || e.FactTime == "" || e.Source == "" || e.SourceRef == "" || e.ContentHash == "" || !slices.Contains(statuses, e.Status) || len(e.Payload) == 0 {
			t.Fatal("entry is not shaped like Anam's", e)
		}
		if _, err := time.Parse(time.RFC3339Nano, e.FactTime); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLiveChecksAgainstTheFake(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	f.override = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("Authorization") != "Bearer "+testToken {
			return false
		}
		switch r.URL.Path {
		case "/v1/definitions":
			writeJSON(w, 200, map[string]any{"definitions": []map[string]any{{"type": typeEvent, "origin": "registered", "current": 1, "versions": []int{1}}}})
		case "/v1/definitions/" + typeEvent:
			_, _ = w.Write([]byte(`{"meta":{"facet_type":"activity.flight-event","definition_version":1},"schema":{"properties":{"id":{"type":"string","pattern":"^event:"}}}}`))
		default:
			return false
		}
		return true
	}
	liveChecks(t, f.client())
}

// Echoes finds the token in a value, or a value cut from the token, and treats
// a token it cannot read as echoed.
func TestEchoesFindsTheToken(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	c := f.client()
	for s, want := range map[string]bool{
		testToken: true, "x" + testToken + "y": true, testToken[3:15]: true,
		"v0.840-1cfaf62": false, testToken[:5]: false, "": false,
	} {
		if got := c.Echoes(s); got != want {
			t.Errorf("%q: %v, want %v", s, got, want)
		}
	}
	gone, err := New(f.srv.URL, filepath.Join(t.TempDir(), "absent.token"), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if !gone.Echoes("v0.840-1cfaf62") {
		t.Fatal("an unreadable token passed a value")
	}
}

// redirector answers on raw TCP, so it can send what net/http's server would
// refuse: /healthz is ready, and every other request is a 302 whose Location
// holds a control character and the token the request carried.
func redirector(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = conn.Close() }()
				r := bufio.NewReader(conn)
				var target, auth string
				for {
					line, err := r.ReadString('\n')
					if err != nil || line == "\r\n" {
						break
					}
					if target == "" {
						target = line
					}
					if v, ok := strings.CutPrefix(line, "Authorization: "); ok {
						auth = strings.TrimSpace(v)
					}
				}
				if strings.Contains(target, "/healthz") {
					_, _ = fmt.Fprint(conn, "HTTP/1.1 200 OK\r\nContent-Length: 6\r\n\r\nready\n")
					return
				}
				_, _ = fmt.Fprintf(conn, "HTTP/1.1 302 Found\r\nLocation: http://elsewhere/\x01%s\r\nContent-Length: 0\r\n\r\n", auth)
			}()
		}
	}()
	return "http://" + ln.Addr().String()
}

// A redirect whose Location will not parse makes net/http quote the header in
// its error before any redirect policy runs. An authenticated call's error
// says only what kind of failure it was.
func TestAMalformedRedirectIsNotQuoted(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	c, err := New(redirector(t), f.token, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	if err := c.Health(t.Context()); err != nil {
		t.Fatal(err)
	}
	_, err = c.Status(t.Context())
	if err == nil || strings.Contains(err.Error(), testToken) || strings.Contains(fmt.Sprintf("%+v", err), testToken) {
		t.Fatalf("%v", err)
	}
	if !errors.Is(err, ErrUnexpected) || !strings.Contains(err.Error(), "unexpected redirect") {
		t.Fatalf("%v", err)
	}
}
