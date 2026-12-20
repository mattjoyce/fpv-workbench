package propose

import (
	"cmp"
	"math"
	"slices"
	"time"
)

// What is matched. An event that is already on Anam keeps its id, and the id says
// nothing the evidence could change (review 1.4 H2, Matt, 2026-12-12, Q3). So a
// detected event is matched to a live one by where it is and not by what it is
// called: the same log, within a tolerance of its offset. An event on Anam that
// names no log (the blocked arms of 12-12 name only a flight and a recording) is
// matched by its instant and its kind. Each live event is taken by at most one
// detected event and the other way round, and the nearest pair goes first.

// detectedAt is what the matcher needs to know of a detected event.
type detectedAt struct {
	logID   string  // "bblog:<12 hex>/<n>" or "txlog:<12 hex>"
	kind    string  // Anam's kind, from the class table
	offsetS float64 // seconds into the log, or into the radio log, of the first jolt
	// lastS is the offset of the incident's last jolt, equal to offsetS for one jolt.
	lastS  float64
	at     time.Time
	placed bool
}

// liveAt is what the matcher needs to know of an event Anam holds.
type liveAt struct {
	id        string
	logID     string // empty for an event that names no log
	kind      string
	offsetS   float64
	hasOffset bool
	at        time.Time
	hasAt     bool
}

// pair is one detected event's match.
type pair struct {
	// Live is the index into the live events. Distance is how far apart they are,
	// in seconds, and Basis how that was measured.
	live     int
	distance float64
	basis    string
	// sameKind says the two agree on the kind. near is how far the live offset is from
	// the detected incident's first jolt.
	sameKind bool
	near     float64
}

// The ways a pair is measured.
const (
	basisOffset  = "log and offset"
	basisInstant = "instant and kind"
)

// distance is how far apart a detected and a live event are, in seconds, and
// false when they cannot be the same event. On a log the live offset is compared
// with the whole span of the incident, from its first jolt to its last: the
// detector groups jolts within 2 s, and a regrouping moves where an incident
// begins by more than the tolerance while the jolt Anam named is still in it. A
// live offset inside the span is at distance zero; near is how far it is from the
// first jolt, which decides between two spans that both hold it.
func distance(d detectedAt, l liveAt) (dist float64, basis string, ok bool) {
	switch {
	case l.logID == "":
		// Nothing but an instant to go by, so the kind must agree as well.
		if !d.placed || !l.hasAt || d.kind != l.kind {
			return 0, "", false
		}
		return math.Abs(d.at.Sub(l.at).Seconds()), basisInstant, true
	case d.logID != l.logID:
		return 0, "", false
	case l.hasOffset:
		return math.Max(0, math.Max(d.offsetS-l.offsetS, l.offsetS-math.Max(d.lastS, d.offsetS))), basisOffset, true
	case d.placed && l.hasAt:
		return math.Abs(d.at.Sub(l.at).Seconds()), basisInstant, true
	}
	return 0, "", false
}

// matchEvents pairs detected events with live ones, one to one, and returns the
// pair of each detected event that has one, by its index. The nearest pairs go
// first, among those that agree on the kind, and then the nearest of the rest; a
// tie goes to the earlier detected event and then the earlier live id, so the
// same inputs give the same pairs in any order they are listed in.
func matchEvents(det []detectedAt, live []liveAt, tolS float64) map[int]pair {
	type cand struct {
		i, j int
		pair
	}
	var cands []cand
	for i, d := range det {
		for j, l := range live {
			dist, basis, ok := distance(d, l)
			if !ok || dist > tolS {
				continue
			}
			if apart(d.kind, l.kind) {
				continue
			}
			cands = append(cands, cand{i, j, pair{live: j, distance: dist, basis: basis, sameKind: d.kind == l.kind, near: math.Abs(d.offsetS - l.offsetS)}})
		}
	}
	out := map[int]pair{}
	taken := map[int]bool{}
	for _, pass := range []bool{true, false} {
		var todo []cand
		for _, c := range cands {
			if c.sameKind == pass || !pass {
				todo = append(todo, c)
			}
		}
		slices.SortFunc(todo, func(a, b cand) int {
			return cmp.Or(cmp.Compare(a.distance, b.distance), cmp.Compare(a.near, b.near), cmp.Compare(a.i, b.i), cmp.Compare(live[a.j].id, live[b.j].id))
		})
		for _, c := range todo {
			if _, done := out[c.i]; done || taken[c.j] {
				continue
			}
			out[c.i] = c.pair
			taken[c.j] = true
		}
	}
	return out
}

func cmpInt(a, b int64) int { return cmp.Compare(a, b) }

// matchFlights pairs the packs measured with the flights Anam holds by the arms
// they share: the pack takes the flight whose arms overlap its own most, one to
// one, the larger overlap first. A pack that shares no arm with any flight has
// none, and is named for its number.
func matchFlights(packs []map[string]bool, live []map[string]bool, ids []string) map[int]int {
	type cand struct{ i, j, n int }
	var cands []cand
	for i, p := range packs {
		for j, l := range live {
			n := 0
			for a := range p {
				if l[a] {
					n++
				}
			}
			if n > 0 {
				cands = append(cands, cand{i, j, n})
			}
		}
	}
	slices.SortFunc(cands, func(a, b cand) int {
		return cmp.Or(cmp.Compare(b.n, a.n), cmp.Compare(a.i, b.i), cmp.Compare(ids[a.j], ids[b.j]))
	})
	out := map[int]int{}
	taken := map[int]bool{}
	for _, c := range cands {
		if _, done := out[c.i]; done || taken[c.j] {
			continue
		}
		out[c.i] = c.j
		taken[c.j] = true
	}
	return out
}

// apart says two kinds may not be paired. An arm and a disarm sit beside the
// events at their place (the turtle at the first frame, the crash or landing at
// the last), so they pair with their own kind and no other, and cannot take an
// older event's id. A turtle flip is the jolt itself, so it may pair with a crash
// or a knock Anam holds at that jolt (and be held as a kind difference for a
// person to judge), but never with the arm's turtle, which it sits beside.
func apart(a, b string) bool {
	if a == b {
		return false
	}
	for _, k := range []string{"arm", "disarm"} {
		if a == k || b == k {
			return true
		}
	}
	return (a == "turtle-flip" && b == "turtle") || (a == "turtle" && b == "turtle-flip")
}
