package propose

import (
	"reflect"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 12, 5, 40, 0, 0, time.UTC)

func det(log, kind string, off float64) detectedAt {
	return detectedAt{logID: log, kind: kind, offsetS: off, at: t0.Add(time.Duration(off * float64(time.Second))), placed: true}
}

func held(id, log, kind string, off float64) liveAt {
	return liveAt{id: id, logID: log, kind: kind, offsetS: off, hasOffset: true, at: t0.Add(time.Duration(off * float64(time.Second))), hasAt: true}
}

func TestAnEventIsMatchedToTheOneOnTheSameLogWithinTheTolerance(t *testing.T) {
	t.Parallel()
	ds := []detectedAt{det("bblog:a/1", "crash", 33.5)}
	for name, tc := range map[string]struct {
		live []liveAt
		want bool
	}{
		"same log, 0.1 s":           {[]liveAt{held("x", "bblog:a/1", "crash", 33.6)}, true},
		"same log, exactly the tol": {[]liveAt{held("x", "bblog:a/1", "crash", 34.0)}, true},
		"same log, just over":       {[]liveAt{held("x", "bblog:a/1", "crash", 34.01)}, false},
		"another log":               {[]liveAt{held("x", "bblog:b/1", "crash", 33.5)}, false},
		"another log of the file":   {[]liveAt{held("x", "bblog:a/2", "crash", 33.5)}, false},
		"another kind":              {[]liveAt{held("x", "bblog:a/1", "manoeuvre", 33.5)}, true},
	} {
		if _, got := matchEvents(ds, tc.live, MatchToleranceS)[0]; got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestEachEventOnAnamIsTakenByAtMostOneDetectedEventAndTheNearestWins(t *testing.T) {
	t.Parallel()
	ds := []detectedAt{det("bblog:a/1", "crash", 31.4), det("bblog:a/1", "crash", 31.7)}
	live := []liveAt{held("near", "bblog:a/1", "crash", 31.65)}
	got := matchEvents(ds, live, MatchToleranceS)
	if len(got) != 1 || got[1].live != 0 {
		t.Fatalf("%+v", got)
	}
	// Two live events, two detected: the pairs are the nearest ones, whatever order they come in.
	live = []liveAt{held("b", "bblog:a/1", "crash", 31.7), held("a", "bblog:a/1", "crash", 31.4)}
	got = matchEvents(ds, live, MatchToleranceS)
	if got[0].live != 1 || got[1].live != 0 {
		t.Errorf("%+v", got)
	}
	reversed := matchEvents([]detectedAt{ds[1], ds[0]}, live, MatchToleranceS)
	if reversed[0].live != 0 || reversed[1].live != 1 {
		t.Errorf("%+v", reversed)
	}
}

func TestTheKindDecidesBetweenTwoEventsAtTheSameDistance(t *testing.T) {
	t.Parallel()
	ds := []detectedAt{det("bblog:a/1", "manoeuvre", 52.4)}
	live := []liveAt{held("knock", "bblog:a/1", "crash", 52.3), held("pull", "bblog:a/1", "manoeuvre", 52.5)}
	if got := matchEvents(ds, live, MatchToleranceS); got[0].live != 1 || !got[0].sameKind {
		t.Errorf("%+v", got)
	}
}

// The blocked arms of 12-12 name only a flight and a recording, so they are
// matched by their instant and their kind.
func TestAnEventWithNoLogIsMatchedByInstantAndKind(t *testing.T) {
	t.Parallel()
	d := det("txlog:b", "rearm-attempt", 0)
	for name, tc := range map[string]struct {
		live liveAt
		want bool
	}{
		"same instant and kind": {liveAt{id: "x", kind: "rearm-attempt", at: t0, hasAt: true}, true},
		"0.3 s out":             {liveAt{id: "x", kind: "rearm-attempt", at: t0.Add(300 * time.Millisecond), hasAt: true}, true},
		"2 s out":               {liveAt{id: "x", kind: "rearm-attempt", at: t0.Add(2 * time.Second), hasAt: true}, false},
		"another kind":          {liveAt{id: "x", kind: "landing", at: t0, hasAt: true}, false},
		"no instant":            {liveAt{id: "x", kind: "rearm-attempt"}, false},
	} {
		if _, got := matchEvents([]detectedAt{d}, []liveAt{tc.live}, MatchToleranceS)[0]; got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestPacksAreMatchedToFlightsByTheArmsTheyShare(t *testing.T) {
	t.Parallel()
	set := func(ids ...string) map[string]bool {
		m := map[string]bool{}
		for _, id := range ids {
			m[id] = true
		}
		return m
	}
	packs := []map[string]bool{set("a", "b", "c"), set("d"), set("e")}
	live := []map[string]bool{set("d", "x"), set("a", "b"), set("a")}
	got := matchFlights(packs, live, []string{"flight:2", "flight:1", "flight:3"})
	// Pack 0 shares two arms with flight:1 and one with flight:3, so it takes flight:1,
	// pack 1 takes flight:2, and pack 2 shares nothing.
	if want := map[int]int{0: 1, 1: 0}; !reflect.DeepEqual(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
}

// A disarm is at the end of the arm and a landing a few seconds before it, and an
// arm is where a turtle is. An arm or a disarm is matched to its own kind and no
// other, in either direction, so no new class takes an id that an event of an old
// class holds, and none of the old ones takes one of theirs.
func TestAnArmAndADisarmAreMatchedToTheirOwnKindOnly(t *testing.T) {
	t.Parallel()
	for _, own := range []string{"arm", "disarm"} {
		for _, other := range []string{"crash", "landing", "turtle", "turtle-flip", "manoeuvre"} {
			if got := matchEvents([]detectedAt{det("bblog:a/1", own, 30)}, []liveAt{held("x", "bblog:a/1", other, 30.2)}, MatchToleranceS); len(got) != 0 {
				t.Errorf("a detected %s took a live %s", own, other)
			}
			if got := matchEvents([]detectedAt{det("bblog:a/1", other, 30)}, []liveAt{held("x", "bblog:a/1", own, 30.2)}, MatchToleranceS); len(got) != 0 {
				t.Errorf("a detected %s took a live %s", other, own)
			}
		}
		if got := matchEvents([]detectedAt{det("bblog:a/1", own, 30)}, []liveAt{held("x", "bblog:a/1", own, 30.2)}, MatchToleranceS); len(got) != 1 || !got[0].sameKind {
			t.Errorf("a detected %s did not take its own: %+v", own, got)
		}
	}
}

// A turtle flip is the jolt itself. Where Anam holds a crash or a knock at that
// jolt, the flip pairs with it as a kind difference (held for a person), and does
// not mint a second fact for the one jolt. It never pairs with the arm's turtle.
func TestATurtleFlipPairsWithACrashAtItsJoltButNotWithTheTurtle(t *testing.T) {
	t.Parallel()
	for _, other := range []string{"crash", "landing", "manoeuvre"} {
		if got := matchEvents([]detectedAt{det("bblog:a/1", "turtle-flip", 30)}, []liveAt{held("x", "bblog:a/1", other, 30.2)}, MatchToleranceS); len(got) != 1 || got[0].sameKind {
			t.Errorf("a detected turtle-flip against a live %s: %+v, want one pair of different kinds", other, got)
		}
	}
	if got := matchEvents([]detectedAt{det("bblog:a/1", "turtle-flip", 0.2)}, []liveAt{held("x", "bblog:a/1", "turtle", 0)}, MatchToleranceS); len(got) != 0 {
		t.Errorf("a detected turtle-flip took the live turtle: %+v", got)
	}
	if got := matchEvents([]detectedAt{det("bblog:a/1", "turtle", 0)}, []liveAt{held("x", "bblog:a/1", "turtle-flip", 0.2)}, MatchToleranceS); len(got) != 0 {
		t.Errorf("a detected turtle took a live turtle-flip: %+v", got)
	}
}
