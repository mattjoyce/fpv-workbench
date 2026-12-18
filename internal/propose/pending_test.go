package propose

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/anam"
	"github.com/mattjoyce/fpv-workbench/internal/wire"
)

func TestReadPendingUsesActualProposalBytesAndPrediction(t *testing.T) {
	t.Parallel()
	a := newRig(t)
	analysis := a.mustPropose()
	a.record.holds(analysis)
	r := newRecRig(t)
	records, _ := r.must()
	r.holdsRecords(records)
	for _, tc := range []struct {
		source  string
		data    []byte
		entries []anam.Entry
	}{
		{Source, analysis.Bytes, a.record.entries},
		{SourceRecords, records.bytes, r.record.entries},
	} {
		t.Run(tc.source, func(t *testing.T) {
			t.Parallel()
			p, err := ReadPending(bytes.NewReader(tc.data), sessionName, tc.source)
			if err != nil || p.Watermark == nil || *p.Watermark != 453 {
				t.Fatalf("%+v %v", p, err)
			}
			got, err := p.Predict(nil, tc.source)
			if err != nil || got != (Counts{New: len(p.lines)}) {
				t.Fatalf("%+v %v", got, err)
			}
			got, err = p.Predict(tc.entries, tc.source)
			if err != nil || got != (Counts{Unchanged: len(p.lines)}) {
				t.Fatalf("%+v %v", got, err)
			}
			entries := append([]anam.Entry{}, tc.entries...)
			entries[0].ContentHash = "sha256:previous"
			got, err = p.Predict(entries, tc.source)
			if err != nil || got != (Counts{Supersede: 1, Unchanged: len(p.lines) - 1}) {
				t.Fatalf("%+v %v", got, err)
			}
		})
	}
}

func TestPendingValidatesHeadersEnvelopeAndIdentity(t *testing.T) {
	t.Parallel()
	header := "// source: fpv-analysis\n// session: session:" + sessionName + "\n// watermark: 0\n"
	line := `{"type":"media.video-quality","payload":{"id":"vq:test","n":1.0}}` + "\n"
	for _, tc := range []struct {
		name, data string
		bad        bool
	}{
		{"valid zero W", header + line, false},
		{"missing W", strings.ReplaceAll(header, "// watermark: 0\n", "") + line, false},
		{"precise W", strings.ReplaceAll(header, "watermark: 0", "watermark: 9007199254740993") + line, false},
		{"wrong source", strings.ReplaceAll(header, "fpv-analysis", "fpv-records") + line, true},
		{"wrong session", strings.ReplaceAll(header, sessionName, "other") + line, true},
		{"bad W", strings.ReplaceAll(header, "watermark: 0", "watermark: -1") + line, true},
		{"repeated W", header + "// watermark: 0\n" + line, true},
		{"late W", header + line + "// watermark: 0\n", true},
		{"invalid envelope", header + "{}\n", true},
		{"wrong source type", header + strings.ReplaceAll(line, "media.video-quality", "activity.flight"), true},
		{"no id", header + `{"type":"media.video-quality","payload":{}}`, true},
		{"duplicate identity", header + line + line, true},
		{"truncated", header + line + `{"type":`, true},
		{"oversized", header + strings.Repeat("x", 4*1024*1024+1), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p, err := ReadPending(strings.NewReader(tc.data), sessionName, Source)
			if (err != nil) != tc.bad {
				t.Fatalf("%+v %v", p, err)
			}
		})
	}
}

func TestPendingMatchesSourceTypeAndIDAndPreservesNumberSpelling(t *testing.T) {
	t.Parallel()
	header := fmt.Sprintf("// source: %s\n// session: session:%s\n// watermark: 0\n", Source, sessionName)
	payload := json.RawMessage(`{"id":"vq:test","n":1.0}`)
	p, err := ReadPending(strings.NewReader(header+`{"type":"media.video-quality","payload":`+string(payload)+"}\n"), sessionName, Source)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := wire.Hash(payload)
	if err != nil {
		t.Fatal(err)
	}
	entry := anam.Entry{Type: TypeVideoQuality, Source: Source, Status: "admitted", Payload: payload, ContentHash: hash}
	for _, change := range []string{"source", "type", "status", "number", "same"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			e := entry
			want := Counts{New: 1}
			switch change {
			case "source":
				e.Source = SourceRecords
			case "type":
				e.Type = TypeRecording
			case "status":
				e.Status = "superseded"
			case "number":
				e.Payload = json.RawMessage(`{"id":"vq:test","n":1}`)
				hash, err := wire.Hash(e.Payload)
				if err != nil {
					t.Fatal(err)
				}
				e.ContentHash = hash
				want = Counts{Supersede: 1}
			case "same":
				want = Counts{Unchanged: 1}
			}
			got, err := p.Predict([]anam.Entry{e}, Source)
			if err != nil || got != want {
				t.Fatalf("%+v %v", got, err)
			}
		})
	}
}

func TestBuildersAndPendingShareLiveIndexRules(t *testing.T) {
	t.Parallel()
	for _, source := range []string{Source, SourceRecords} {
		for _, kind := range []string{"other source", "duplicate", "missing id"} {
			t.Run(source+"/"+kind, func(t *testing.T) {
				t.Parallel()
				var entry anam.Entry
				var build func([]anam.Entry) error
				if source == Source {
					r := newRig(t)
					p := r.mustPropose()
					r.record.holds(p)
					expected := r.mustPropose().Bytes
					entry = r.record.entries[0]
					build = func(extra []anam.Entry) error {
						r.record.entries = append(r.record.entries, extra...)
						got, err := r.propose()
						if err == nil && !bytes.Equal(got.Bytes, expected) {
							t.Error("foreign source changed analysis proposal bytes")
						}
						return err
					}
				} else {
					r := newRecRig(t)
					b, _ := r.must()
					r.holdsRecords(b)
					expected, _ := r.must()
					entry = r.record.entries[0]
					build = func(extra []anam.Entry) error {
						r.record.entries = append(r.record.entries, extra...)
						got, _, err := r.records()
						if err == nil && !bytes.Equal(got.bytes, expected.bytes) {
							t.Error("foreign source changed records proposal bytes")
						}
						return err
					}
				}
				extra := entry
				bad := kind != "other source"
				switch kind {
				case "other source":
					extra.Source = "another-source"
					extra.ContentHash = "sha256:foreign"
				case "missing id":
					extra.Payload = json.RawMessage(`{}`)
				}
				pending := Pending{lines: []line{{typ: entry.Type, payload: entry.Payload, hash: entry.ContentHash}}}
				got, err := pending.Predict([]anam.Entry{entry, extra}, source)
				if (err != nil) != bad || !bad && got != (Counts{New: 1}) {
					t.Fatalf("%+v %v", got, err)
				}
				if err := build([]anam.Entry{extra}); (err != nil) != bad {
					t.Fatalf("builder error %v, want bad %v", err, bad)
				}
			})
		}
	}
}
