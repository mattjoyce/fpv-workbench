//go:build darwin || linux

package status

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/anam"
	"github.com/mattjoyce/fpv-workbench/internal/propose"
	"github.com/mattjoyce/fpv-workbench/internal/wire"
)

const qualityLine = `{"type":"media.video-quality","payload":{"id":"vq:test","value":1.0}}`
const recordsLine = `{"type":"activity.flight","payload":{"id":"flight:test","value":1.0}}`

func proposalPath(root, source string) string {
	return filepath.Join(root, "anam/out/2026-01-02/workbench-"+name+"-"+source+".jsonl")
}

func proposalText(source, watermark, lines string) string {
	return fmt.Sprintf("// source: %s\n// session: %s\n%s%s\n", source, sid, watermark, lines)
}

func (a *invented) holdProposal(t *testing.T, source, line string) {
	t.Helper()
	var env struct {
		Type    string         `json:"type"`
		Payload map[string]any `json:"payload"`
	}
	if err := json.Unmarshal([]byte(line), &env); err != nil {
		t.Fatal(err)
	}
	var raw struct {
		Payload json.RawMessage `json:"payload"`
	}
	if err := json.Unmarshal([]byte(line), &raw); err != nil {
		t.Fatal(err)
	}
	hash, err := wire.Hash(raw.Payload)
	if err != nil {
		t.Fatal(err)
	}
	a.add(env.Type, "admitted", env.Payload)
	a.mu.Lock()
	defer a.mu.Unlock()
	entries := a.entries[env.Type]
	entries[len(entries)-1]["source"] = source
	entries[len(entries)-1]["content_hash"] = hash
	// add marshals numbers through float64, so retain the actual numeric lexemes.
	entries[len(entries)-1]["payload"] = raw.Payload
}

func tree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			out[path] = "directory"
			return nil
		}
		data, err := os.ReadFile(path)
		out[path] = sum(string(data))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestProposalHandoff(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, header, state, verdict string
		admitted, changed, offline   bool
		want                         propose.Counts
		wantSend                     int
	}{
		{name: "new analysis and unchanged records", header: "// watermark: 7\n", state: "ready", verdict: proposalSend, want: propose.Counts{New: 1}, wantSend: 1},
		{name: "all unchanged", header: "// watermark: 7\n", state: "ready", verdict: proposalNothing, admitted: true, want: propose.Counts{Unchanged: 1}},
		{name: "supersede", header: "// watermark: 7\n", state: "ready", verdict: proposalSend, admitted: true, changed: true, want: propose.Counts{Supersede: 1}, wantSend: 1},
		{name: "older unchanged", header: "// watermark: 6\n", state: "ready", verdict: proposalNothing, admitted: true, want: propose.Counts{Unchanged: 1}},
		{name: "missing watermark", state: "stale", verdict: proposalStale, want: propose.Counts{New: 1}},
		{name: "Anam down", header: "// watermark: 7\n", state: Unknown, verdict: proposalUnknown, offline: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			line := qualityLine
			if tc.admitted {
				w.anam.holdProposal(t, propose.Source, qualityLine)
			}
			if tc.changed {
				line = strings.Replace(line, "1.0", "2.0", 1)
			}
			w.anam.holdProposal(t, propose.SourceRecords, recordsLine)
			if tc.name == "older unchanged" {
				w.anam.remember(t, 6)
			}
			write(t, proposalPath(w.root, propose.Source), proposalText(propose.Source, tc.header, line))
			write(t, proposalPath(w.root, propose.SourceRecords), proposalText(propose.SourceRecords, "// watermark: 7\n", recordsLine))
			// Another session and an unrelated outbox file never enter this handoff.
			write(t, strings.Replace(proposalPath(w.root, propose.Source), name+"-", name+"-other-", 1), "not this session")
			write(t, filepath.Join(w.root, "anam/out/2026-01-02/fpv.jsonl"), "not a workbench proposal")
			before := tree(t, w.root)
			if tc.offline {
				w.anam.srv.Close()
			}
			r := w.status(Options{})
			p := r.Proposals
			if p.State != tc.state || p.Verdict != tc.verdict || len(p.Files) != 2 || len(p.Send) != tc.wantSend {
				t.Fatalf("%+v", p)
			}
			if tc.offline {
				if r.ExitCode() != 3 || p.Files[0].Counts != nil || p.Files[0].WatermarkMatches != nil || p.Files[0].State != Unknown {
					t.Fatalf("%+v", r)
				}
			} else if r.ExitCode() != 0 || p.Files[0].Counts == nil || *p.Files[0].Counts != tc.want || p.Files[1].Verdict != "unchanged" {
				t.Fatalf("%+v", r)
			}
			if len(p.Send) > 0 && p.Send[0] != p.Files[0].Path {
				t.Fatalf("wrong send order %+v", p)
			}
			if !reflect.DeepEqual(before, tree(t, w.root)) {
				t.Fatal("status changed the data root")
			}
			if _, err := os.Stat(w.cfg.CacheDir); !os.IsNotExist(err) {
				t.Fatalf("status created a cache %v", err)
			}
			var text strings.Builder
			if err := r.WriteText(&text); err != nil || !strings.Contains(text.String(), "proposals: "+tc.verdict) || strings.Contains(text.String(), "PROPOSED") {
				t.Fatalf("%s %v", text.String(), err)
			}
			raw, err := json.Marshal(r)
			if err != nil || strings.Contains(string(raw), `"proposed"`) || !strings.Contains(string(raw), `"schema":"workbench.status/2"`) {
				t.Fatalf("%s %v", raw, err)
			}
		})
	}
}

func TestBothChangedFilesGoAnalysisThenRecordsAndStaleBlocksBoth(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for _, source := range []string{propose.SourceRecords, propose.Source} {
		line := qualityLine
		if source == propose.SourceRecords {
			line = recordsLine
		}
		write(t, proposalPath(w.root, source), proposalText(source, "// watermark: 7\n", line))
	}
	r := w.status(Options{})
	if len(r.Proposals.Send) != 2 || !strings.HasSuffix(r.Proposals.Send[0], "fpv-analysis.jsonl") || !strings.HasSuffix(r.Proposals.Send[1], "fpv-records.jsonl") {
		t.Fatal(r.Proposals)
	}
	w.anam.holdProposal(t, propose.SourceRecords, recordsLine)
	w.anam.remember(t, 6)
	w.anam.mu.Lock()
	delete(w.anam.entries, propose.TypeFlight)
	w.anam.mu.Unlock()
	write(t, proposalPath(w.root, propose.SourceRecords), proposalText(propose.SourceRecords, "// watermark: 6\n", recordsLine))
	r = w.status(Options{})
	if r.Proposals.State != "stale" || len(r.Proposals.Send) != 0 || r.Proposals.Files[0].Counts.New != 1 || r.Proposals.Files[1].Counts.New != 1 || r.Proposals.Files[0].Verdict != "pending" || r.Proposals.Files[1].Verdict != "stale" {
		t.Fatal(r.Proposals)
	}
}

func TestInvalidOrEscapingProposalBlocksSend(t *testing.T) {
	t.Parallel()
	for _, escape := range []bool{false, true} {
		t.Run(fmt.Sprint(escape), func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			file := proposalPath(w.root, propose.Source)
			write(t, proposalPath(w.root, propose.SourceRecords), proposalText(propose.SourceRecords, "// watermark: 7\n", recordsLine))
			write(t, file, proposalText(propose.Source, "// watermark: 7\n", qualityLine+"\ninvalid"))
			if escape {
				if err := os.Remove(file); err != nil {
					t.Fatal(err)
				}
				external := filepath.Join(t.TempDir(), "external.jsonl")
				write(t, external, proposalText(propose.Source, "// watermark: 7\n", qualityLine))
				if err := os.Symlink(external, file); err != nil {
					t.Fatal(err)
				}
			}
			r := w.status(Options{})
			if r.ExitCode() != 3 || r.Proposals.State != Unknown || len(r.Proposals.Send) != 0 || r.Proposals.Files[0].Counts != nil || r.Proposals.Files[0].Reason == "" || r.Proposals.Files[0].Verdict != "unknown" || r.Proposals.Files[1].Verdict != "pending" {
				t.Fatal(r.Proposals)
			}
		})
	}
}

// A blocked proposal read cannot hold up the other sources or mutate the report
// after the deadline. A FIFO exercises the syscall case that context cannot end.
func TestBlockedProposalReadLeavesAnamKnown(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	file := proposalPath(w.root, propose.Source)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(file, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// Opening both ends releases the abandoned reader; closing gives it EOF.
		f, err := os.OpenFile(file, os.O_RDWR, 0)
		if err != nil {
			t.Error(err)
			return
		}
		if err := f.Close(); err != nil {
			t.Error(err)
		}
	})
	start := time.Now()
	// Leave room for the real HTTP reads under the full parallel race suite.
	r := w.status(Options{Deadline: 2 * time.Second})
	if time.Since(start) > 10*time.Second || r.ExitCode() != 3 || r.Anam.W == nil || *r.Anam.W != 7 || r.Proposals.State != Unknown {
		t.Fatalf("%+v", r)
	}
}

func TestStatusWithoutProposalsAndWithNonDateSession(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for _, session := range []string{name, "old"} {
		if session != name {
			write(t, filepath.Join(w.root, "flights", session, "evidence", "note.txt"), "old session")
		}
		c := w.status(Options{})
		if session != name {
			client, err := anam.New(w.cfg.AnamURL, w.cfg.TokenFile, time.Second)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(client.Close)
			c = Run(context.Background(), w.cfg, session, Options{Anam: anam.NewReader(client)})
		}
		if c.Proposals.State != "ready" || c.Proposals.Verdict != proposalNothing || len(c.Proposals.Files) != 0 || len(c.Proposals.Send) != 0 {
			t.Fatal(c.Proposals)
		}
	}
}

func (a *invented) remember(t *testing.T, w uint64) {
	t.Helper()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.history == nil {
		a.history = map[uint64]map[string][]map[string]any{}
	}
	raw, err := json.Marshal(a.entries)
	if err != nil {
		t.Fatal(err)
	}
	var snapshot map[string][]map[string]any
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		t.Fatal(err)
	}
	a.history[w] = snapshot
}

func TestProposalFreshnessAcrossWatermarks(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"unrelated session", "named id changed", "unnamed session member changed", "analysis landed then records", "unlinked named id reversion is stricter than check_state", "history unavailable", "zero watermark"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			header := "// watermark: 7\n"
			// Before proposing, a session member may already exist with another payload.
			if kind == "named id changed" || kind == "unlinked named id reversion is stricter than check_state" {
				w.anam.holdProposal(t, propose.Source, strings.Replace(qualityLine, "1.0", "0.0", 1))
			}
			w.anam.remember(t, 7)
			w.anam.mu.Lock()
			w.anam.head = 8
			if kind == "named id changed" {
				delete(w.anam.entries, propose.TypeVideoQuality)
			}
			w.anam.mu.Unlock()
			want := "ready"
			sends := 2
			switch kind {
			case "named id changed":
				w.anam.holdProposal(t, propose.Source, strings.Replace(qualityLine, "1.0", "2.0", 1))
				want, sends = "stale", 0
			case "unnamed session member changed":
				w.anam.holdProposal(t, propose.Source, `{"type":"media.video-quality","payload":{"id":"vq:other","session_id":"`+sid+`"}}`)
				want, sends = "stale", 0
			case "analysis landed then records":
				w.anam.holdProposal(t, propose.Source, qualityLine)
				sends = 1
			case "unlinked named id reversion is stricter than check_state":
				w.anam.mu.Lock()
				delete(w.anam.entries, propose.TypeVideoQuality)
				w.anam.mu.Unlock()
				w.anam.holdProposal(t, propose.Source, strings.Replace(qualityLine, "1.0", "2.0", 1))
				w.anam.remember(t, 8)
				w.anam.mu.Lock()
				w.anam.entries = w.anam.history[7]
				w.anam.head = 9
				w.anam.mu.Unlock()
				want, sends = "stale", 0
			case "history unavailable":
				w.anam.mu.Lock()
				w.anam.changes = []anam.Change{{Seq: 8}} // incomplete history must fail closed
				w.anam.mu.Unlock()
				want, sends = Unknown, 0
			case "zero watermark":
				header = "// watermark: 0\n"
				fallthrough
			default:
				w.anam.holdProposal(t, propose.Source, `{"type":"media.video-quality","payload":{"id":"vq:elsewhere","session_id":"session:other"}}`)
			}
			w.anam.mu.Lock()
			if kind != "history unavailable" {
				facet := w.anam.entries[propose.TypeVideoQuality][0]["facet_id"].(string)
				w.anam.changes = []anam.Change{{Seq: 8, FacetID: facet, ArtifactVersion: 2, Kind: "superseded"}}
				if kind == "unlinked named id reversion is stricter than check_state" {
					w.anam.changes = append(w.anam.changes, anam.Change{Seq: 9, FacetID: facet, ArtifactVersion: 3, Kind: "superseded"})
				}
			}
			w.anam.mu.Unlock()
			for _, source := range []string{propose.Source, propose.SourceRecords} {
				line := qualityLine
				if source == propose.SourceRecords {
					line = recordsLine
				}
				write(t, proposalPath(w.root, source), proposalText(source, header, line))
			}
			r := w.status(Options{})
			if r.Proposals.State != want || len(r.Proposals.Send) != sends {
				t.Fatalf("%+v", r.Proposals)
			}
			if kind == "analysis landed then records" && (r.Proposals.Files[0].Verdict != "unchanged" || r.Proposals.Files[1].Verdict != "pending" || r.Proposals.Send[0] != r.Proposals.Files[1].Path) {
				t.Fatal(r.Proposals)
			}
			if kind == "history unavailable" && r.ExitCode() != 3 {
				t.Fatal(r)
			}
		})
	}
}

func TestProposalFreshnessThroughSessionMembershipJoins(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, typ, anchor, member string
	}{
		{
			name:   "flight arms",
			typ:    propose.TypeBlackbox,
			anchor: `{"type":"activity.flight","payload":{"id":"flight:joined","session_id":"session:SESSION","arms":[{"log_id":"bblog:joined"}]}}`,
			member: `{"type":"activity.flight.betaflight","payload":{"id":"bblog:joined","value":1.0}}`,
		},
		{
			name:   "flight recordings",
			typ:    propose.TypeRecording,
			anchor: `{"type":"activity.flight","payload":{"id":"flight:joined","session_id":"session:SESSION","recordings":[{"recording_id":"rec:joined"}]}}`,
			member: `{"type":"media.recording","payload":{"id":"rec:joined","value":1.0}}`,
		},
		{
			name:   "path folder",
			typ:    propose.TypeRecording,
			member: `{"type":"media.recording","payload":{"id":"rec:joined","path":"flights/SESSION/evidence/video/clip.mov","value":1.0}}`,
		},
		{
			name:   "file.path folder",
			typ:    propose.TypeRadio,
			member: `{"type":"activity.flight.edgetx","payload":{"id":"txlog:joined","file":{"path":"flights/SESSION/evidence/RadioLogs/log.csv"},"value":1.0}}`,
		},
		{
			name:   "flight_id",
			typ:    propose.TypeEvent,
			anchor: `{"type":"activity.flight","payload":{"id":"flight:joined","session_id":"session:SESSION"}}`,
			member: `{"type":"activity.flight-event","payload":{"id":"event:joined","flight_id":"flight:joined","value":1.0}}`,
		},
		{
			name:   "log_id",
			typ:    propose.TypeEvent,
			anchor: `{"type":"activity.flight.betaflight","payload":{"id":"bblog:joined","session_id":"session:SESSION"}}`,
			member: `{"type":"activity.flight-event","payload":{"id":"event:joined","log_id":"bblog:joined","value":1.0}}`,
		},
		{
			name:   "recording_id",
			typ:    propose.TypeVideoQuality,
			anchor: `{"type":"media.recording","payload":{"id":"rec:joined","session_id":"session:SESSION"}}`,
			member: `{"type":"media.video-quality","payload":{"id":"vq:joined","recording_id":"rec:joined","value":1.0}}`,
		},
		{
			name:   "placement target",
			typ:    propose.TypePlacement,
			anchor: `{"type":"activity.flight.betaflight","payload":{"id":"bblog:joined","session_id":"session:SESSION"}}`,
			member: `{"type":"analysis.placement","payload":{"id":"placement:joined","target":{"id":"bblog:joined"},"value":1.0}}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, session := range []string{name, name + "-other"} {
				t.Run(session, func(t *testing.T) {
					t.Parallel()
					w := newWorld(t)
					source, line := propose.Source, qualityLine
					if tc.typ == propose.TypeEvent {
						source, line = propose.SourceRecords, recordsLine
					}
					if tc.anchor != "" {
						w.anam.holdProposal(t, source, strings.ReplaceAll(tc.anchor, "SESSION", session))
					}
					member := strings.ReplaceAll(tc.member, "SESSION", session)
					w.anam.holdProposal(t, source, member)
					w.anam.remember(t, 7)
					w.anam.mu.Lock()
					delete(w.anam.entries, tc.typ)
					w.anam.head = 8
					w.anam.mu.Unlock()
					w.anam.holdProposal(t, source, strings.Replace(member, "1.0", "2.0", 1))
					w.anam.mu.Lock()
					facet := w.anam.entries[tc.typ][0]["facet_id"].(string)
					w.anam.changes = []anam.Change{{Seq: 8, FacetID: facet, ArtifactVersion: 2, Kind: "superseded"}}
					w.anam.mu.Unlock()
					write(t, proposalPath(w.root, source), proposalText(source, "// watermark: 7\n", line))

					r := w.status(Options{})
					if r.ExitCode() != 0 || len(r.Proposals.Files) != 1 {
						t.Fatalf("%+v", r)
					}
					fresh := session != name
					state, verdict, sends := "stale", "stale", 0
					if fresh {
						state, verdict, sends = "ready", "pending", 1
					}
					f := r.Proposals.Files[0]
					if f.WatermarkMatches == nil || *f.WatermarkMatches != fresh || f.State != state || f.Verdict != verdict || r.Proposals.State != state || len(r.Proposals.Send) != sends || f.Counts == nil || *f.Counts != (propose.Counts{New: 1}) {
						t.Fatalf("file %+v, proposals %+v", f, r.Proposals)
					}
				})
			}
		})
	}
}

func TestProposalFreshnessRequiresRememberedHistory(t *testing.T) {
	t.Parallel()
	for _, missing := range []string{"none", "header", "event"} {
		t.Run(missing, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			if missing != "header" {
				w.anam.remember(t, 7)
			}
			w.anam.holdProposal(t, propose.Source, `{"type":"media.video-quality","payload":{"id":"vq:elsewhere","session_id":"session:other"}}`)
			if missing != "event" {
				w.anam.remember(t, 8)
			}
			w.anam.mu.Lock()
			w.anam.head = 9
			facet := w.anam.entries[propose.TypeVideoQuality][0]["facet_id"].(string)
			w.anam.changes = []anam.Change{{Seq: 8, FacetID: facet, ArtifactVersion: 2, Kind: "superseded"}}
			w.anam.mu.Unlock()
			write(t, proposalPath(w.root, propose.Source), proposalText(propose.Source, "// watermark: 7\n", qualityLine))
			r := w.status(Options{})
			if len(r.Proposals.Files) != 1 {
				t.Fatal(r.Proposals)
			}
			f := r.Proposals.Files[0]
			if missing == "none" {
				if r.ExitCode() != 0 || r.Proposals.State != "ready" || f.Verdict != "pending" || f.WatermarkMatches == nil || !*f.WatermarkMatches || len(r.Proposals.Send) != 1 {
					t.Fatalf("file %+v, proposals %+v", f, r.Proposals)
				}
			} else if r.ExitCode() != 3 || r.Proposals.State != Unknown || f.State != Unknown || f.Verdict != "unknown" || !strings.Contains(f.Reason, "HTTP 500") || f.Counts != nil || f.WatermarkMatches != nil || len(r.Proposals.Send) != 0 {
				t.Fatalf("file %+v, proposals %+v", f, r.Proposals)
			}
		})
	}
}

func TestProposalFreshnessSkipsIntermediateSnapshotsForPureAdmissions(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.anam.remember(t, 7)
	// Admit 200 unrelated facts after watermark 7 without remembering snapshots 8..206.
	// If freshness tried to fetch intermediate snapshots for pure admissions, fake Anam
	// would return HTTP 500.
	var changes []anam.Change
	for seq := uint64(8); seq <= 207; seq++ {
		w.anam.holdProposal(t, propose.Source, fmt.Sprintf(`{"type":"media.video-quality","payload":{"id":"vq:other-%d","session_id":"session:other"}}`, seq))
		w.anam.mu.Lock()
		entries := w.anam.entries[propose.TypeVideoQuality]
		fid := entries[len(entries)-1]["facet_id"].(string)
		w.anam.mu.Unlock()
		changes = append(changes, anam.Change{Seq: seq, FacetID: fid, ArtifactVersion: 1, Kind: "admitted"})
	}
	w.anam.mu.Lock()
	w.anam.head = 207
	w.anam.changes = changes
	w.anam.mu.Unlock()
	write(t, proposalPath(w.root, propose.Source), proposalText(propose.Source, "// watermark: 7\n", qualityLine))
	r := w.status(Options{})
	if len(r.Proposals.Files) != 1 {
		t.Fatal(r.Proposals)
	}
	f := r.Proposals.Files[0]
	if r.ExitCode() != 0 || r.Proposals.State != "ready" || f.Verdict != "pending" || f.WatermarkMatches == nil || !*f.WatermarkMatches || len(r.Proposals.Send) != 1 {
		t.Fatalf("file %+v, proposals %+v", f, r.Proposals)
	}
}

func TestProposalFreshnessCatchesTransientMembershipViaSupersededOrTombstonedWitness(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.anam.remember(t, 7)
	// Seq 8: admit a flight for THIS session referencing log:transient.
	w.anam.holdProposal(t, propose.SourceRecords, `{"type":"activity.flight","payload":{"id":"flight:transient","session_id":"`+sid+`","arms":[{"log_id":"bblog:transient/1"}]}}`)
	w.anam.mu.Lock()
	flightFacet := w.anam.entries[propose.TypeFlight][len(w.anam.entries[propose.TypeFlight])-1]["facet_id"].(string)
	w.anam.mu.Unlock()
	w.anam.remember(t, 8)
	// Seq 9: admit a placement targeting bblog:transient/1 (guarded by fpv-analysis).
	w.anam.holdProposal(t, propose.Source, `{"type":"`+propose.TypePlacement+`","payload":{"id":"place:transient","target":{"id":"bblog:transient/1"}}}`)
	w.anam.mu.Lock()
	placeFacet := w.anam.entries[propose.TypePlacement][len(w.anam.entries[propose.TypePlacement])-1]["facet_id"].(string)
	w.anam.mu.Unlock()
	w.anam.remember(t, 9)
	// Seq 10: tombstone the flight so at head=10 the placement no longer looks linked to sid.
	w.anam.mu.Lock()
	w.anam.entries[propose.TypeFlight] = nil
	w.anam.head = 10
	w.anam.changes = []anam.Change{
		{Seq: 8, FacetID: flightFacet, ArtifactVersion: 1, Kind: "admitted"},
		{Seq: 9, FacetID: placeFacet, ArtifactVersion: 1, Kind: "admitted"},
		{Seq: 10, FacetID: flightFacet, ArtifactVersion: 1, Kind: "tombstoned"},
	}
	w.anam.mu.Unlock()
	write(t, proposalPath(w.root, propose.Source), proposalText(propose.Source, "// watermark: 7\n", qualityLine))
	r := w.status(Options{})
	if len(r.Proposals.Files) != 1 {
		t.Fatal(r.Proposals)
	}
	f := r.Proposals.Files[0]
	if r.ExitCode() != 0 || r.Proposals.State != "stale" || f.Verdict != "stale" || f.WatermarkMatches == nil || *f.WatermarkMatches {
		t.Fatalf("expected stale on transient membership, got file %+v, proposals %+v", f, r.Proposals)
	}
}

func TestBlockedAlignmentDoesNotConsumeProposalFreshnessDeadline(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	write(t, proposalPath(w.root, propose.Source), proposalText(propose.Source, "// watermark: 7\n", qualityLine))
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	r := w.status(Options{Deadline: 2 * time.Second, Align: aligner{block: block}})
	if r.ExitCode() != 3 || r.Proposals.State != "ready" || r.Proposals.Files[0].Verdict != "pending" || len(r.Proposals.Send) != 1 {
		t.Fatal(r.Proposals)
	}
}

func TestFreshnessReadsOnlyTheSubmittersSourceTypeWindows(t *testing.T) {
	t.Parallel()
	for _, source := range []string{propose.Source, propose.SourceRecords} {
		t.Run(source, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			unguarded, line := propose.TypeEvent, qualityLine
			if source == propose.SourceRecords {
				unguarded, line = propose.TypeVideoQuality, recordsLine
			}
			w.anam.mu.Lock()
			// This type is outside this source's check_state read windows. Its bad
			// facet metadata must not poison an otherwise complete source snapshot.
			w.anam.entries[unguarded] = []map[string]any{{"type": unguarded, "status": "admitted", "source": "elsewhere", "payload": map[string]string{"id": "other"}}}
			w.anam.mu.Unlock()
			write(t, proposalPath(w.root, source), proposalText(source, "// watermark: 7\n", line))
			r := w.status(Options{})
			if r.Proposals.State != "ready" || len(r.Proposals.Send) != 1 || r.Proposals.Files[0].Verdict != "pending" {
				t.Fatal(r.Proposals)
			}
		})
	}
}

// An all-unchanged file needs no freshness, so a freshness error for it, such as
// a header W with no remembered history, cannot block a pending file.
func TestAnUnchangedFilesFreshnessErrorDoesNotBlockAPendingFile(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.anam.holdProposal(t, propose.Source, qualityLine)
	w.anam.remember(t, 7) // history for the records header, none for the analysis header at 6
	w.anam.mu.Lock()
	w.anam.head = 8
	facet := w.anam.entries[propose.TypeVideoQuality][0]["facet_id"].(string)
	w.anam.changes = []anam.Change{{Seq: 8, FacetID: facet, ArtifactVersion: 1, Kind: "admitted"}}
	w.anam.mu.Unlock()
	write(t, proposalPath(w.root, propose.Source), proposalText(propose.Source, "// watermark: 6\n", qualityLine))
	write(t, proposalPath(w.root, propose.SourceRecords), proposalText(propose.SourceRecords, "// watermark: 7\n", recordsLine))
	r := w.status(Options{})
	p := r.Proposals
	if len(p.Files) != 2 {
		t.Fatalf("%+v", p)
	}
	a, rec := p.Files[0], p.Files[1]
	if r.ExitCode() != 0 || p.State != "ready" || a.Verdict != "unchanged" || a.State != "ready" || rec.Verdict != "pending" || len(p.Send) != 1 || p.Send[0] != rec.Path {
		t.Fatalf("exit %d, analysis %+v, records %+v, proposals %+v", r.ExitCode(), a, rec, p)
	}
	if a.Counts == nil || *a.Counts != (propose.Counts{Unchanged: 1}) {
		t.Errorf("counts %+v", a.Counts)
	}
}

// A source stuck where no context reaches is not waited for after the caller has
// gone, however much of the deadline is left.
func TestASourceStuckPastItsContextIsNotWaitedForAfterTheCallerGivesUp(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	opt := Options{Version: "test", Deadline: 5 * time.Second, Align: aligner{block: block}}
	c, err := anam.New(w.cfg.AnamURL, w.cfg.TokenFile, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	opt.Anam = anam.NewReader(c)
	start := time.Now()
	r := Run(ctx, w.cfg, name, opt)
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("status waited %s after its caller gave up", took)
	}
	if r.ExitCode() != 3 {
		t.Fatalf("exit %d", r.ExitCode())
	}
}
