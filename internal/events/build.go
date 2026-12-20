package events

import (
	"fmt"
	"math"
	"strings"

	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

// place is where an arm sits on the radio clock, when it does.
type place struct {
	placed        bool
	startMs       int64
	zone          string
	by            string
	confidence    string
	uncertaintyMs *int64
}

// builder makes events from what the detector found, with the table that names
// their kinds and the clips they may be in.
type builder struct {
	checked Checked
	params  Params
	clips   Clips
}

// make fills the parts of an event every class has: the kind from the table, the
// time, the clip and the method.
func (b builder) make(class Class, src Source, offsetS float64, pl place, title, detail string, v Values) Event {
	kind, sev, ok := b.checked.Kind(class)
	e := Event{Class: class, Kind: kind, Severity: sev, Proposable: ok, Title: title, Detail: detail, Source: src,
		OffsetS: ms(offsetS), Values: v, Method: Method, Thresholds: &b.params}
	at := At{File: src.File, Log: src.Log, OffsetS: offsetS}
	if pl.placed {
		e.Placed = true
		e.AtMs = pl.startMs + int64(math.Round(offsetS*1000))
		e.At = clock(e.AtMs, pl.zone)
		e.PlacedBy, e.Confidence, e.UncertaintyMs = pl.by, pl.confidence, pl.uncertaintyMs
		at.InstantMs, at.HasInstant, at.LogUncertaintyMs = e.AtMs, true, pl.uncertaintyMs
	}
	e.Clip = b.clips.Locate(at)
	return e
}

// armEvents makes the events of one arm: the arm itself at the log's first frame,
// a turtle for an arm that started on its back, an event for each incident, and
// the disarm at the log's last frame. The disarm is beside the crash or landing
// that ends the arm and does not replace it. A log with no length gets an arm and
// no disarm, as the explorer does.
func (b builder) armEvents(src Source, arm Arm, pl place) []Event {
	out := []Event{b.make(Armed, src, 0, pl, "armed",
		fmt.Sprintf("The arm began: the first frame of the blackbox log, with the craft %s.", arm.Start), Values{Start: arm.Start})}
	if arm.Turtle {
		title := "turtle, flipped upright"
		if arm.End != Upright {
			title = "turtle, ended " + lie(arm.End)
		}
		detail := fmt.Sprintf("The arm started on its back (z %s g) and ended %s.", g1(arm.StartZ), arm.End)
		armS := round(arm.DurationS, 1)
		out = append(out, b.make(Turtle, src, 0, pl, title, detail, Values{Start: arm.Start, End: arm.End, ArmS: &armS}))
	}
	for _, inc := range arm.Incidents {
		out = append(out, b.incident(src, arm, inc, pl))
	}
	if arm.DurationS > 0 {
		armS := round(arm.DurationS, 1)
		out = append(out, b.make(Disarmed, src, arm.DurationS, pl, "disarmed",
			fmt.Sprintf("The arm ended %s s after it began: the last frame of the blackbox log, with the craft %s.", g1(armS), arm.End), Values{End: arm.End}))
	}
	return out
}

func (b builder) incident(src Source, arm Arm, inc Incident, pl place) Event {
	peak := inc.Jolts[inc.Peak]
	thr, width := peak.Throttle, peak.WidthMs
	last := ms(inc.Jolts[len(inc.Jolts)-1].OffsetS)
	v := Values{Rest: inc.Rest, Jolts: len(inc.Jolts), PeakG: round(peak.G, 1), WidthMs: &width, LastJoltS: &last}
	if thr != traces.Missing {
		// A row without a throttle reading says nothing, so the value is left out.
		v.Throttle = &thr
	}
	for _, j := range inc.Jolts {
		v.JoltG = append(v.JoltG, round(j.G, 1))
	}
	var title, then string
	switch inc.Class {
	case Crash, Landing:
		gap := round(*inc.EndedS, 1)
		v.EndedS, v.End = &gap, arm.End
		then = fmt.Sprintf("then the arm ended %s %s s later", arm.End, g1(gap))
		title = "touchdown and disarm"
		if inc.Class == Crash {
			title = "crash, ended " + lie(arm.End)
			if inc.Rest != nil {
				then = fmt.Sprintf("then stayed down at zero throttle for %s s until the arm ended %s", g1(inc.Rest.DurationS), arm.End)
			}
		}
	case Takeoff:
		title, then = "bump on takeoff, flew on", "then flying went on"
	case Pull:
		title = "hard pull, sustained g"
	case TurtleFlip:
		title, then = "flip back over", "in an arm that started on its back"
	default:
		title, then = "knock, flew on", "then flying went on"
	}
	var detail string
	if inc.Class == Pull {
		detail = fmt.Sprintf("Sustained %s g, %d ms wide at half its peak: a hard manoeuvre, not an impact.", g1(v.PeakG), width)
	} else {
		gs := make([]string, len(v.JoltG))
		for i, g := range v.JoltG {
			gs[i] = g1(g)
		}
		noun := "Jolt"
		if len(gs) > 1 {
			noun = "Jolts"
		}
		detail = fmt.Sprintf("%s of %s (%d ms wide at half the peak), %s.", noun, strings.Join(gs, " g, ")+" g", width, then)
	}
	e := b.make(inc.Class, src, inc.OffsetS(), pl, title, detail, v)
	if inc.Class == Pull {
		e.Values.Jolts = 0 // a pull is one sustained jolt, not a count
		e.Values.JoltG = nil
	}
	return e
}

// lie says how a craft lay in words that fit "ended ...".
func lie(a Attitude) string {
	switch a {
	case Inverted:
		return "upside down"
	case Tipped:
		return "on its side"
	}
	return string(a)
}
