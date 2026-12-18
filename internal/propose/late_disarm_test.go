package propose

import (
	"encoding/json"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/events"
)

func TestALateCrashSupersedesTheMachineKnockUnderItsExistingId(t *testing.T) {
	t.Parallel()
	for _, edit := range []string{"", "title", "detail", "note", "severity", "inferred", "evidence"} {
		t.Run(edit, func(t *testing.T) {
			t.Parallel()
			r := newRecRig(t)
			tr := r.in.Traces.(fakeTraces)
			f := tr[boxPath]
			f.Logs[0] = recLog(1, 60, 1, -1, recSpike{at: 20, g: 6, rows: 3})
			tr[boxPath] = f
			before, _ := r.must()
			old := payloads(t, before)[knockID]
			old["id"] = "event:2026-12-12-existing-impact"
			old["note"] = "Classed from the accelerometer by workbench events (accelerometer-jolts/1); not yet checked on video."
			switch edit {
			case "title", "detail", "note":
				old[edit] = "Matt checked this on video."
			case "severity":
				old[edit] = "major"
			case "inferred":
				old[edit] = false
			case "evidence":
				old[edit] = []string{"blackbox", "pilot"}
			}
			raw, err := json.Marshal(old)
			if err != nil {
				t.Fatal(err)
			}
			r.holdsRaw(TypeEvent, string(raw))
			z, _ := f.Logs[0].Column("acc_z")
			thr, _ := f.Logs[0].Column("rc_throttle")
			for i := 21 * 100; i < f.Logs[0].Rows; i++ {
				z.Data[i] = -2048
				thr.Data[i] = 1000
			}
			after, rep := r.must()
			got := payloads(t, after)
			const id = "event:2026-12-12-existing-impact"
			if got[knockID] != nil || got[id] == nil {
				t.Fatalf("id changed or duplicate minted %v", keysOf(got))
			}
			e := got[id]
			if edit == "" {
				if e["title"] != "crash, ended upside down" || e["severity"] != "major" {
					t.Fatalf("stale classification %v", e)
				}
				if factOf(rep, id).Outcome != OutcomeSupersede {
					t.Fatal("not a supersession")
				}
				for _, k := range rep.Records.Kept {
					if k.ID == id {
						t.Errorf("refreshed fields falsely reported kept %+v", k)
					}
				}
			} else if e["title"] != old["title"] || e["detail"] != old["detail"] || e["note"] != old["note"] || e["severity"] != old["severity"] {
				t.Fatalf("human judgement replaced %v", e)
			}
			v := e["values"].(map[string]any)
			if v["rest_throttle_max"] != 1000.0 || v["rest_z_min_g"] != -1.0 || v["rest_z_max_g"] != -1.0 || v["ended_s"] != 40.0 || v["rest_s"] != 38.0 {
				t.Fatalf("missing evidence %v", v)
			}
			if after.facts[id].Detected.Method != events.Method {
				t.Fatal("wrong detector method")
			}
			r.holdsRecords(after)
			_, again := r.must()
			if factOf(again, id).Outcome != OutcomeUnchanged {
				t.Fatalf("rerun not a fixed point %+v", factOf(again, id))
			}
		})
	}
}

// The real correction travels through detection, matching, field settlement and
// the live definition. Reads only, with no proposal committed and no POST.
func TestLiveLateDisarmCrashKeepsTheExistingId(t *testing.T) {
	t.Parallel()
	cfg := machineConfig(t)
	liveRecordForTest(t, cfg)
	for _, tc := range []struct{ session, id string }{
		{"2026-12-17-wentworth-common", "event:2026-12-17-5d683b966dd7-43786"},
		{"2026-12-17-peace-park", "event:2026-12-17-91e4c27b5f73-10945"},
	} {
		t.Run(tc.session, func(t *testing.T) {
			rep, err := Explain(t.Context(), cfg, tc.id, tc.session, Options{Version: "test", DryRun: true, Out: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			var p struct{ ID, Kind, Severity, Title string }
			if err := json.Unmarshal(rep.Proposed, &p); err != nil {
				t.Fatal(err)
			}
			if rep.Match == nil || rep.Match.ID != tc.id || rep.Detected.Class != events.Crash || rep.Detected.Values.Rest == nil || p.ID != tc.id || p.Kind != "crash" || p.Severity != "major" || p.Title != "crash, ended upside down" {
				t.Fatalf("incorrect proposal %+v", rep)
			}
			if rep.Outcome != OutcomeSupersede && rep.Outcome != OutcomeUnchanged {
				t.Fatalf("minted or held %+v", rep)
			}
		})
	}
}
