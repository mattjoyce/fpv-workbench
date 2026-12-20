package events

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/align"
)

// schemaWith is the schema of the definition copy with its kind enumeration
// edited: the kinds in drop taken out and the kinds in add put in.
func schemaWith(t *testing.T, drop, add []string) []byte {
	t.Helper()
	_, schema, _ := definitionCopy(t)
	var s map[string]any
	if err := json.Unmarshal(schema, &s); err != nil {
		t.Fatal(err)
	}
	kind := s["properties"].(map[string]any)["kind"].(map[string]any)
	var keep []any
	for _, k := range kind["enum"].([]any) {
		if !slices.Contains(drop, k.(string)) {
			keep = append(keep, k)
		}
	}
	for _, k := range add {
		if !slices.Contains(drop, k) && !slices.Contains(keep, any(k)) {
			keep = append(keep, k)
		}
	}
	kind["enum"] = keep
	out, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

var awaiting = []Class{Armed, Disarmed, TurtleFlip}

// What Anam's definition was on 20 Dec (version 1) names none of the three kinds.
// The run goes on, and each of the three says what it is waiting for.
func TestADefinitionWithoutTheThreeKindsLeavesThemNotProposableAndNamesWhatTheyWaitFor(t *testing.T) {
	t.Parallel()
	c, err := Check(1, schemaWith(t, []string{"arm", "disarm", "turtle-flip"}, nil))
	if err != nil {
		t.Fatalf("a definition behind the table stopped the run: %v", err)
	}
	want := map[Class]string{Armed: "arm", Disarmed: "disarm", TurtleFlip: "turtle-flip"}
	for _, m := range c.Mappings() {
		kind, waits := want[m.Class]
		if !waits {
			if m.Awaits != "" || (m.Kind != "" && !m.Proposable) {
				t.Errorf("%s waits: %+v", m.Class, m)
			}
			continue
		}
		if m.Proposable || m.Kind != "" || m.Severity != "" || m.Awaits != kind || !strings.Contains(m.Why, `"`+kind+`"`) || !strings.Contains(m.Why, "version 1") {
			t.Errorf("%s: %+v", m.Class, m)
		}
		if k, sev, ok := c.Kind(m.Class); ok || k != "" || sev != "" {
			t.Errorf("%s has %q %q", m.Class, k, sev)
		}
	}
	// The classes with kinds on the definition are still proposable.
	for _, class := range []Class{Crash, Landing, Knock, Takeoff, Pull, Turtle, Blocked} {
		if _, _, ok := c.Kind(class); !ok {
			t.Errorf("%s lost its kind", class)
		}
	}
}

func TestADefinitionThatNamesTheThreeKindsProposesThem(t *testing.T) {
	t.Parallel()
	c, err := Check(2, schemaWith(t, nil, []string{"arm", "disarm", "turtle-flip"}))
	if err != nil {
		t.Fatal(err)
	}
	for class, kind := range map[Class]string{Armed: "arm", Disarmed: "disarm", TurtleFlip: "turtle-flip"} {
		k, sev, ok := c.Kind(class)
		if !ok || k != kind || sev != "info" {
			t.Errorf("%s is %q %q %v", class, k, sev, ok)
		}
	}
	for _, m := range c.Mappings() {
		if m.Awaits != "" {
			t.Errorf("%s still waits for %q", m.Class, m.Awaits)
		}
	}
}

// Only the rows Anam was asked to add may wait. Any other row whose kind or
// severity the definition lacks still stops the run, whether or not the waiting
// rows are there.
func TestARowThatMayNotWaitStillFailsWhenTheWaitingRowsAreAbsentToo(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		drop []string
		want string
	}{
		"turtle is missing, and so are the three": {[]string{"turtle", "arm", "disarm", "turtle-flip"}, "turtle: kind \"turtle\""},
		"rearm-attempt is missing":                {[]string{"rearm-attempt", "arm"}, "blocked: kind"},
		"crash is missing":                        {[]string{"crash"}, "crash: kind"},
	} {
		_, err := Check(1, schemaWith(t, c.drop, nil))
		if !errors.Is(err, ErrTable) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
		if err != nil {
			for _, class := range awaiting {
				if strings.Contains(err.Error(), string(class)+": kind") {
					t.Errorf("%s: a waiting class was called wrong: %v", name, err)
				}
			}
		}
	}
	// A waiting row is only excused for its kind. A severity the definition lacks is the table's fault.
	var s map[string]any
	if err := json.Unmarshal(schemaWith(t, []string{"arm"}, nil), &s); err != nil {
		t.Fatal(err)
	}
	s["properties"].(map[string]any)["severity"] = map[string]any{"enum": []any{"minor", "major"}}
	raw, _ := json.Marshal(s)
	if _, err := Check(1, raw); !errors.Is(err, ErrTable) || !strings.Contains(err.Error(), `arm: severity "info"`) {
		t.Errorf("a waiting row with an unknown severity: %v", err)
	}
}

// The three rows that wait are the three the card names, and no other.
func TestOnlyArmDisarmAndTurtleFlipMayWait(t *testing.T) {
	t.Parallel()
	var got []Class
	for _, m := range table {
		if m.awaits {
			got = append(got, m.class)
		}
	}
	slices.Sort(got)
	want := slices.Clone(awaiting)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("rows that wait: %v", got)
	}
	for _, kind := range []string{"arm", "disarm", "turtle-flip"} {
		if !SeparateKind(kind) {
			t.Errorf("%s is not a separate kind", kind)
		}
	}
	for _, kind := range []string{"crash", "landing", "turtle", "manoeuvre", "rearm-attempt", ""} {
		if SeparateKind(kind) {
			t.Errorf("%s is a separate kind", kind)
		}
	}
}

func armOf(t *testing.T, r Report, class Class, log int) Event {
	t.Helper()
	for _, e := range find(t, r, class) {
		if e.Source.Log == log {
			return e
		}
	}
	t.Fatalf("no %s in log %d among %d events", class, log, len(r.Events))
	return Event{}
}

// Every arm of a blackbox file begins with an arm event and ends with a disarm,
// beside the crash or landing and not in place of it.
func TestEachBlackboxArmHasAnArmAtItsStartAndADisarmAtItsEnd(t *testing.T) {
	t.Parallel()
	r, _ := assembled(t)
	// Log 1 is 30 s long and ended upside down after a jolt at 27 s; log 2 is a 10 s turtle.
	arm, disarm, crash := armOf(t, r, Armed, 1), armOf(t, r, Disarmed, 1), armOf(t, r, Crash, 1)
	if arm.Kind != "arm" || arm.Severity != "info" || !arm.Proposable || arm.Title != "armed" || arm.OffsetS != 0 {
		t.Errorf("arm %+v", arm)
	}
	if disarm.Kind != "disarm" || disarm.Severity != "info" || !disarm.Proposable || disarm.Title != "disarmed" || disarm.OffsetS != 30 {
		t.Errorf("disarm %+v", disarm)
	}
	if crash.OffsetS != 27 || crash.Class != Crash {
		t.Errorf("the crash was replaced: %+v", crash)
	}
	// Placed on the radio clock like the incidents, with the same method and the clip
	// found the same way: the clip began 5 s before the log.
	if !arm.Placed || arm.AtMs != startMs || arm.PlacedBy != align.MethodThrottle || !disarm.Placed || disarm.AtMs != startMs+30_000 {
		t.Errorf("at %d (%v) and %d (%v)", arm.AtMs, arm.Placed, disarm.AtMs, disarm.Placed)
	}
	if arm.Clip == nil || arm.Clip.TimeS != 5 || disarm.Clip == nil || disarm.Clip.TimeS != 35 {
		t.Errorf("clips %+v %+v", arm.Clip, disarm.Clip)
	}
	if arm.Values.Start != Upright || disarm.Values.End != Inverted {
		t.Errorf("values %+v %+v", arm.Values, disarm.Values)
	}
	// Log 2 started on its back: an arm and a turtle share the first millisecond.
	if a, tu := armOf(t, r, Armed, 2), armOf(t, r, Turtle, 2); a.OffsetS != tu.OffsetS || a.Values.Start != Inverted {
		t.Errorf("%+v %+v", a, tu)
	}
	// One arm and one disarm for each of the three logs, and the arm count of the report adds them.
	if got := r.Summary.Classes; got[Armed] != 3 || got[Disarmed] != 3 {
		t.Errorf("%v", got)
	}
}

func TestAnArmInALogWithNoPlacementHasAnOffsetAndNoInstant(t *testing.T) {
	t.Parallel()
	r, _ := assembled(t)
	for _, e := range []Event{armOf(t, r, Armed, 3), armOf(t, r, Disarmed, 3)} {
		if e.Placed || e.At != "" || e.AtMs != 0 || e.Clip != nil || !e.Proposable {
			t.Errorf("%+v", e)
		}
	}
	if d := armOf(t, r, Disarmed, 3); d.OffsetS != 30 {
		t.Errorf("%+v", d)
	}
}

// A radio log that never armed has nothing that armed, so no arm and no disarm.
func TestABlockedRadioLogGetsNoArmEvent(t *testing.T) {
	t.Parallel()
	r, _ := assembled(t)
	for _, e := range r.Events {
		if e.Source.Type == "radio" && (e.Class == Armed || e.Class == Disarmed) {
			t.Errorf("%+v", e)
		}
	}
	if len(find(t, r, Blocked)) != 1 {
		t.Errorf("the blocked arm was lost")
	}
}

// A log with no length has no end to disarm at, as in the explorer.
func TestALogWithNoLengthGetsAnArmAndNoDisarm(t *testing.T) {
	t.Parallel()
	b := builder{checked: mustChecked(t), params: DefaultParams()}
	evs := b.armEvents(Source{Type: "blackbox", File: boxFile, Log: 1}, Arm{Start: Upright, End: Upright}, place{})
	if len(evs) != 1 || evs[0].Class != Armed {
		t.Errorf("%+v", evs)
	}
}
