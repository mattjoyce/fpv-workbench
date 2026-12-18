package anam

import (
	"net/http"
	"testing"
)

func TestChangesRequiresCompleteHistoryThroughPinnedHead(t *testing.T) {
	t.Parallel()
	event := `{"seq":8,"facet_id":"facet:x","artifact_version":2,"kind":"superseded"}`
	for _, tc := range []struct {
		name, body string
		bad        bool
	}{
		{"complete", `{"w":9,"index_seq":9,"changes":[` + event + `]}`, false},
		{"empty", `{"w":9,"index_seq":9,"changes":[]}`, false},
		{"behind", `{"w":7,"index_seq":9,"changes":[]}`, true},
		{"unindexed", `{"w":9,"index_seq":8,"changes":[]}`, true},
		{"absent", `{"w":9,"index_seq":9}`, true},
		{"null", `{"w":9,"index_seq":9,"changes":null}`, true},
		{"duplicate", `{"w":9,"index_seq":9,"changes":[` + event + `,` + event + `]}`, true},
		{"missing identity", `{"w":9,"index_seq":9,"changes":[{"seq":8}]}`, true},
		{"past head", `{"w":7,"index_seq":7,"changes":[` + event + `]}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFake(t)
			f.override = func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path != "/v1/changes" {
					t.Errorf("unexpected route %s", r.URL.Path)
				}
				if r.Method != http.MethodGet || r.URL.Query().Get("since") != "0001-01-01T00:00:00Z" || r.URL.Query().Get("zone") != "UTC" {
					t.Error("history must use an absolute event lower bound")
				}
				_, _ = w.Write([]byte(tc.body))
				return true
			}
			_, err := NewReader(f.client()).Changes(t.Context(), 8)
			if (err != nil) != tc.bad {
				t.Fatal(err)
			}
		})
	}
}

func TestFacetsAtPinsEveryReadAndZeroIsEmpty(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	f.bump = true
	reader := NewReader(f.client())
	got, err := reader.FacetsAt(t.Context(), 0, typeRecord)
	if err != nil || got.W != 0 || len(got.Entries) != 0 || len(f.requests()) != 0 {
		t.Fatal(got, err)
	}
	got, err = reader.FacetsAt(t.Context(), 7, typeRecord, typeRadio)
	if err != nil || got.W != 7 {
		t.Fatal(got, err)
	}
	for _, q := range f.requests() {
		if q.Get("w") != "7" {
			t.Fatal(q)
		}
	}
	f.mu.Lock()
	f.ignoreW = true
	f.mu.Unlock()
	if _, err := reader.FacetsAt(t.Context(), 7, typeRecord); err == nil {
		t.Fatal("accepted a historical read answered at head")
	}
}
