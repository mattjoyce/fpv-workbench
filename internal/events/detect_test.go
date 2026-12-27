package events

import (
	"errors"
	"math"
	"slices"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

func classes(a Arm) []Class {
	var out []Class
	for _, i := range a.Incidents {
		out = append(out, i.Class)
	}
	return out
}

func detect(t *testing.T, l traces.Log) Arm {
	t.Helper()
	a, err := Detect(l, DefaultParams())
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func wantClasses(t *testing.T, a Arm, want ...Class) {
	t.Helper()
	got := classes(a)
	if len(got) != len(want) {
		t.Fatalf("classes %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("classes %v, want %v", got, want)
		}
	}
}

func TestAQuietArmHasNoIncidents(t *testing.T) {
	t.Parallel()
	a := detect(t, synthLog(30, 1, 1))
	wantClasses(t, a)
	if a.Start != Upright || a.End != Upright || a.Turtle || a.Mode != "acro" || a.EndVolts != 3.7 {
		t.Errorf("%+v", a)
	}
}

func TestAKnockThatWasFlownOn(t *testing.T) {
	t.Parallel()
	a := detect(t, synthLog(30, 1, 1, spike{at: 10, g: 6, rows: 3}))
	wantClasses(t, a, Knock)
	j := a.Incidents[0].Jolts[0]
	if math.Abs(j.OffsetS-10) > 0.011 || j.G < 6 || j.G > 6.2 || j.WidthMs != 20 {
		t.Errorf("%+v", j)
	}
}

func TestAJoltBelowTheThresholdIsNotOne(t *testing.T) {
	t.Parallel()
	wantClasses(t, detect(t, synthLog(30, 1, 1, spike{at: 10, g: 3.7, rows: 3})))
}

func TestAChangedThresholdChangesWhatIsFound(t *testing.T) {
	t.Parallel()
	l := synthLog(30, 1, 1, spike{at: 10, g: 6, rows: 3})
	p := DefaultParams()
	p.JoltG = 8
	a, err := Detect(l, p)
	if err != nil {
		t.Fatal(err)
	}
	wantClasses(t, a)
}

func TestAJoltInTheFirstSecondsIsABumpOnTakeoff(t *testing.T) {
	t.Parallel()
	wantClasses(t, detect(t, synthLog(30, 1, 1, spike{at: 1.6, g: 6, rows: 3})), Takeoff)
}

func TestJoltsWithinTwoSecondsAreOneIncidentAndMoreAreTwo(t *testing.T) {
	t.Parallel()
	a := detect(t, synthLog(40, 1, 1, spike{at: 10, g: 12, rows: 2}, spike{at: 11.5, g: 6, rows: 2}))
	wantClasses(t, a, Knock)
	inc := a.Incidents[0]
	if len(inc.Jolts) != 2 || inc.Peak != 0 {
		t.Errorf("%+v", inc)
	}
	b := detect(t, synthLog(40, 1, 1, spike{at: 10, g: 6, rows: 2}, spike{at: 12.5, g: 6, rows: 2}))
	wantClasses(t, b, Knock, Knock)
}

func TestTheStrongerOfTwoPeaksWithinASecondIsTheJolt(t *testing.T) {
	t.Parallel()
	a := detect(t, synthLog(40, 1, 1, spike{at: 10, g: 5, rows: 2}, spike{at: 10.8, g: 9, rows: 2}))
	wantClasses(t, a, Knock)
	if got := a.Incidents[0].Jolts; len(got) != 1 || got[0].G < 9 {
		t.Errorf("%+v", got)
	}
}

func TestTheIncidentThatEndsAnArmNotUprightIsACrash(t *testing.T) {
	t.Parallel()
	a := detect(t, synthLog(30, 1, -1, spike{at: 26, g: 12, rows: 2}, spike{at: 27.5, g: 10, rows: 2}))
	wantClasses(t, a, Crash)
	inc := a.Incidents[0]
	if inc.EndedS == nil || *inc.EndedS < 2.4 || *inc.EndedS > 2.6 {
		t.Errorf("ended %v", inc.EndedS)
	}
	if a.End != Inverted {
		t.Errorf("%v", a.End)
	}
}

func TestAnArmThatEndsOnItsSideIsTipped(t *testing.T) {
	t.Parallel()
	a := detect(t, synthLog(30, 1, 0.2, spike{at: 27, g: 12, rows: 2}))
	wantClasses(t, a, Crash)
	if a.End != Tipped {
		t.Errorf("%v", a.End)
	}
}

func TestTheIncidentThatEndsAnArmUprightIsALanding(t *testing.T) {
	t.Parallel()
	wantClasses(t, detect(t, synthLog(30, 1, 1, spike{at: 27, g: 5, rows: 2})), Landing)
}

func TestAJoltFarFromTheEndOfTheArmIsAKnockEvenIfTheCraftEndsInverted(t *testing.T) {
	t.Parallel()
	// The last jolt is 4.8 s before the end: it flew on.
	wantClasses(t, detect(t, synthLog(40, 1, -1, spike{at: 35.2, g: 12, rows: 2})), Knock)
}

func TestOnlyTheLastIncidentEndsTheArm(t *testing.T) {
	t.Parallel()
	a := detect(t, synthLog(40, 1, -1, spike{at: 30, g: 8, rows: 2}, spike{at: 37, g: 12, rows: 2}))
	wantClasses(t, a, Knock, Crash)
}

func TestAJoltWiderThanAPullIsAPullAndNotAnIncident(t *testing.T) {
	t.Parallel()
	// 21 rows is 200 ms at half the peak.
	a := detect(t, synthLog(40, 1, 1, spike{at: 10, g: 4.7, rows: 21}, spike{at: 11.5, g: 9, rows: 2}))
	wantClasses(t, a, Pull, Knock)
	if w := a.Incidents[0].Jolts[0].WidthMs; w != 200 {
		t.Errorf("width %d", w)
	}
	// 150 ms is not wider than 150 ms.
	wantClasses(t, detect(t, synthLog(40, 1, 1, spike{at: 10, g: 4.7, rows: 16})), Knock)
}

func TestAPullThatEndsTheArmHidesTheCrashAsItDidInTheScript(t *testing.T) {
	t.Parallel()
	a := detect(t, synthLog(30, 1, -1, spike{at: 26, g: 5, rows: 21}))
	wantClasses(t, a, Pull)
}

func TestAnArmThatStartsInvertedIsATurtleAndItsJoltsAreTheFlip(t *testing.T) {
	t.Parallel()
	a := detect(t, synthLog(10, -1, 1, spike{at: 3, g: 5, rows: 2}, spike{at: 6, g: 5, rows: 21}))
	if !a.Turtle || a.Start != Inverted || a.End != Upright {
		t.Errorf("%+v", a)
	}
	wantClasses(t, a, TurtleFlip, TurtleFlip)
}

func TestMissingReadingsAreNotJolts(t *testing.T) {
	t.Parallel()
	l := synthLog(30, 1, 1)
	x, _ := l.Column("acc_x")
	for i := 1000; i < 1010; i++ {
		x.Data[i] = traces.Missing
	}
	wantClasses(t, detect(t, l))
}

func TestALogThatCannotBeReadIsUnusableAndSaysSo(t *testing.T) {
	t.Parallel()
	noAcc := synthLog(10, 1, 1)
	noAcc.Columns = noAcc.Columns[:1]
	back := synthLog(10, 1, 1)
	tm, _ := back.Column("time_us")
	tm.Data[500], tm.Data[501] = tm.Data[501], tm.Data[500]
	flat := synthLog(10, 1, 1)
	ft, _ := flat.Column("time_us")
	for i := range ft.Data {
		ft.Data[i] = 7
	}
	short := synthLog(10, 1, 1)
	short.Rows = 1
	for name, l := range map[string]traces.Log{"no accelerometer": noAcc, "time goes back": back, "clock does not advance": flat, "one row": short} {
		if _, err := Detect(l, DefaultParams()); !errors.Is(err, ErrUnusable) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestThresholdsThatCannotWorkAreRefused(t *testing.T) {
	t.Parallel()
	p := DefaultParams()
	p.JoltG = 0
	if _, err := Detect(synthLog(10, 1, 1), p); err == nil {
		t.Error("a zero threshold was accepted")
	}
}

func TestTheModeIsTheArmedOneWithMostRows(t *testing.T) {
	t.Parallel()
	l := synthLog(10, 1, 1)
	mode, _ := l.Column("flight_mode")
	for i := range mode.Data {
		mode.Data[i] = 2 // angle
		if i%5 == 0 {
			mode.Data[i] = 3
		}
	}
	if m := detect(t, l).Mode; m != "angle" {
		t.Errorf("mode %q", m)
	}
	l.Columns = l.Columns[:len(l.Columns)-1]
	noMode := detect(t, l)
	if noMode.Mode != "unknown" || len(noMode.Modes) != 0 {
		t.Errorf("mode %q modes %v with no mode column", noMode.Mode, noMode.Modes)
	}
}

func TestArmedModesListsEverySustainedModeAndDropsSwitchTransits(t *testing.T) {
	t.Parallel()
	// 6 s angle -> 0.3 s horizon (switch transit) -> 13.7 s acro.
	l := synthLog(20, 1, 1)
	mode, _ := l.Column("flight_mode")
	for i := range mode.Data {
		tSec := float64(i) / rateHz
		switch {
		case tSec < 6.0:
			mode.Data[i] = 2 // angle
		case tSec < 6.3:
			mode.Data[i] = 3 // horizon transit (< 1 s)
		default:
			mode.Data[i] = 1 // acro
		}
	}
	a := detect(t, l)
	if a.Mode != "acro" || !slices.Equal(a.Modes, []string{"angle", "acro"}) {
		t.Errorf("got mode=%q modes=%v, want acro [angle acro]", a.Mode, a.Modes)
	}

	// Genuine >= 1 s horizon is included.
	l2 := synthLog(12, 1, 1)
	m2, _ := l2.Column("flight_mode")
	for i := range m2.Data {
		tSec := float64(i) / rateHz
		switch {
		case tSec < 4.0:
			m2.Data[i] = 2 // angle
		case tSec < 5.5:
			m2.Data[i] = 3 // horizon (1.5 s)
		default:
			m2.Data[i] = 1 // acro
		}
	}
	a2 := detect(t, l2)
	if a2.Mode != "acro" || !slices.Equal(a2.Modes, []string{"angle", "horizon", "acro"}) {
		t.Errorf("got mode=%q modes=%v, want acro [angle horizon acro]", a2.Mode, a2.Modes)
	}

	// A short arm (< 1 s) falls back to its dominant mode.
	l3 := synthLog(0.4, 1, 1)
	m3, _ := l3.Column("flight_mode")
	for i := range m3.Data {
		m3.Data[i] = 2 // angle
	}
	a3 := detect(t, l3)
	if a3.Mode != "angle" || !slices.Equal(a3.Modes, []string{"angle"}) {
		t.Errorf("got mode=%q modes=%v, want angle [angle]", a3.Mode, a3.Modes)
	}
}

func TestRoundingIsPythonsAndHasNoNegativeZero(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		v      float64
		places int
		want   float64
	}{{2.675, 2, 2.67}, {4.35, 1, 4.3}, {0.125, 2, 0.12}, {-0.0001, 1, 0}, {5.55, 1, 5.5}} {
		if got := round(c.v, c.places); got != c.want || math.Signbit(got) != math.Signbit(c.want) {
			t.Errorf("round(%v, %d) = %v, want %v", c.v, c.places, got, c.want)
		}
	}
}
