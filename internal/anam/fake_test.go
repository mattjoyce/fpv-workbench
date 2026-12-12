package anam

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"
)

const testToken = "invented-token-0123456789abcdef-not-real"

// fake is an invented Anam. It answers /v1/timeline for the entries it holds,
// refuses a read of more than limit entries with 413, and records every request.
type fake struct {
	t     *testing.T
	srv   *httptest.Server
	token string // file path

	mu       sync.Mutex
	head     int64 // the W of a read that names none
	bump     bool  // the head moves after each timeline read
	ignoreW  bool  // a read that names a W is answered at the head anyway
	limit    int   // the most entries one answer may hold; 0 is no limit
	lie      int   // added to the count a 413 reports
	data     map[string][]Entry
	queries  []url.Values
	auths    []string
	override func(w http.ResponseWriter, r *http.Request) bool
}

func newFake(t *testing.T) *fake {
	t.Helper()
	f := &fake{t: t, head: 100, data: map[string][]Entry{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	f.token = filepath.Join(t.TempDir(), "reader.token")
	if err := os.WriteFile(f.token, []byte(testToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fake) client() *Client {
	f.t.Helper()
	c, err := New(f.srv.URL, f.token, 2*time.Second)
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(c.Close)
	return c
}

func (f *fake) add(typ, id, factTime, status, payload string) {
	f.data[typ] = append(f.data[typ], Entry{
		FacetID: "facet-" + id, Type: typ, FactTime: factTime, Source: "fpv-test", SourceRef: "fpv-test:" + id,
		Status: status, Classification: "Normal", ContentHash: "sha256:" + fmt.Sprintf("%064x", len(f.data[typ])),
		Payload: json.RawMessage(payload),
	})
}

func (f *fake) requests() []url.Values {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]url.Values(nil), f.queries...)
}

func (f *fake) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.override != nil && f.override(w, r) {
		return
	}
	if r.URL.Path == "/healthz" {
		_, _ = w.Write([]byte("ready\n"))
		return
	}
	f.auths = append(f.auths, r.Header.Get("Authorization"))
	if r.Header.Get("Authorization") != "Bearer "+testToken {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if r.Header.Get(timeoutHeader) == "" {
		f.t.Error("a call carried no " + timeoutHeader)
	}
	switch r.URL.Path {
	case "/v1/status":
		writeJSON(w, 200, map[string]any{"version": "v0.1-test", "subject": "test", "ledger_id": "L", "w": f.head,
			"sources": []map[string]string{{"source": "fpv-test", "last_scan_at": "2026-01-01T00:00:00.000000000Z"}}, "added_later": 1})
	case "/v1/timeline":
		f.timeline(w, r)
	default:
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no route"})
	}
}

func (f *fake) timeline(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f.queries = append(f.queries, q)
	if q.Get("zone") == "" || q.Get("zone") == "Local" {
		writeJSON(w, 400, map[string]string{"error": "no zone"})
		return
	}
	at := f.head
	if s := q.Get("w"); s != "" {
		at, _ = strconv.ParseInt(s, 10, 64)
	}
	if f.ignoreW {
		at = f.head
	}
	if f.bump {
		f.head++
	}
	var hits []Entry
	for _, e := range f.data[q.Get("type")] {
		ft, _ := time.Parse(time.RFC3339Nano, e.FactTime)
		if s := q.Get("from"); s != "" {
			if from, _ := time.Parse(time.RFC3339, s); ft.Before(from) {
				continue
			}
		}
		if s := q.Get("to"); s != "" {
			if to, _ := time.Parse(time.RFC3339, s); !ft.Before(to) {
				continue
			}
		}
		hits = append(hits, e)
	}
	if f.limit > 0 && len(hits) > f.limit {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{
			"error": "too big", "code": "result_too_large",
			"too_large": map[string]any{"matched": len(hits) + f.lie, "bytes": 1000, "max_bytes": 500, "narrow": []string{"from", "to"}},
		})
		return
	}
	writeJSON(w, 200, map[string]any{"w": at, "live": 99, "shown": len(hits), "canonical": "sha256:00", "entries": hits, "added_later": true})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
