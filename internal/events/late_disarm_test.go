package events

import (
	"strconv"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

// lateLog rests after an impact at 10 s, with a delayed switch disarm.
func lateLog(duration, z float64, extra ...spike) traces.Log {
	l := synthLog(duration, 1, z, append([]spike{{at: 10, g: 14.3, rows: 3}}, extra...)...)
	l.Info["clean_end"] = "true"
	az, _ := l.Column("acc_z")
	thr, _ := l.Column("rc_throttle")
	for i := 11 * rateHz; i < l.Rows; i++ {
		az.Data[i] = int64(z * 2048)
		thr.Data[i] = 1000
	}
	for _, name := range []string{"gyro_roll", "gyro_pitch", "gyro_yaw"} {
		l.Columns = append(l.Columns, traces.Column{Name: name, Type: traces.I32, Data: make([]int64, l.Rows)})
	}
	return l
}

func TestALateDisarmDoesNotTurnACrashIntoAKnock(t *testing.T) {
	t.Parallel()
	for _, duration := range []float64{20, 120} {
		a := detect(t, lateLog(duration, -1))
		wantClasses(t, a, Crash)
	}
}

func TestAnUprightTouchdownIsNotALateDisarmCrash(t *testing.T) {
	t.Parallel()
	a := detect(t, lateLog(30, 1))
	for _, i := range a.Incidents {
		if i.Class == Crash {
			t.Fatal("upright touchdown became a crash")
		}
	}
}

func TestLateDisarmNeedsContinuousEvidence(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"throttle resumed", "upright flight", "missing throttle", "missing acceleration", "time gap", "unclean end", "unknown end"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := lateLog(30, -1)
			switch name {
			case "throttle resumed":
				c, _ := l.Column("rc_throttle")
				c.Data[20*rateHz] = 1300
			case "upright flight":
				c, _ := l.Column("acc_z")
				for i := 20 * rateHz; i < 22*rateHz; i++ {
					c.Data[i] = 2048
				}
			case "missing throttle":
				c, _ := l.Column("rc_throttle")
				c.Data[20*rateHz] = traces.Missing
			case "missing acceleration":
				c, _ := l.Column("acc_z")
				c.Data[20*rateHz] = traces.Missing
			case "time gap":
				c, _ := l.Column("time_us")
				for i := 20 * rateHz; i < l.Rows; i++ {
					c.Data[i] += 1_000_000
				}
			case "unclean end":
				l.Info["clean_end"] = "false"
			case "unknown end":
				delete(l.Info, "clean_end")
			}
			wantClasses(t, detect(t, l), Knock)
		})
	}
}

func TestATippedStillCraftCanBeACrashWithoutBeingInverted(t *testing.T) {
	t.Parallel()
	l := lateLog(30, 0)
	x, _ := l.Column("acc_x")
	for i := 11 * rateHz; i < l.Rows; i++ {
		x.Data[i] = 2048
	}
	wantClasses(t, detect(t, l), Crash)
	gyro, _ := l.Column("gyro_roll")
	gyro.Data[20*rateHz] = 1000
	wantClasses(t, detect(t, l), Knock)
}

func TestMissingGyrosCanProveInversionButCannotProveStillness(t *testing.T) {
	t.Parallel()
	for _, z := range []float64{-1, 0} {
		l := lateLog(30, z)
		x, _ := l.Column("acc_x")
		if z == 0 {
			for i := 11 * rateHz; i < l.Rows; i++ {
				x.Data[i] = 2048
			}
		}
		l.Columns = l.Columns[:len(l.Columns)-3]
		want := Crash
		if z == 0 {
			want = Knock
		}
		wantClasses(t, detect(t, l), want)
	}
}

func TestLateDisarmEvidenceReachesTheEventValues(t *testing.T) {
	t.Parallel()
	a := detect(t, lateLog(30, -1))
	b := builder{params: DefaultParams()}
	e := b.incident(Source{}, a, a.Incidents[0], place{})
	r := e.Values.Rest
	if r == nil || r.StartS != 12 || r.DurationS != 18 || r.ZMinG != -1 || r.ZMaxG != -1 || r.ThrottleMax != 1000 || r.GyroMaxDPS == nil || *r.GyroMaxDPS != 0 {
		t.Fatalf("rest evidence %+v", r)
	}
	if e.Values.EndedS == nil || *e.Values.EndedS != 20 || e.Values.End != Inverted {
		t.Fatalf("end evidence %+v", e.Values)
	}
}

// A wide pulse after the impact is a pull, an incident of its own, though it is
// grouped with the impact. The late disarm crash is still the impact.
func TestALateDisarmCrashFollowedByAPullIsStillACrash(t *testing.T) {
	t.Parallel()
	pull := spike{at: 11.5, g: 6, rows: 21} // 200 ms wide, over PullWidthMs
	for _, duration := range []float64{30, 13} {
		a := detect(t, lateLog(duration, -1, pull))
		wantClasses(t, a, Crash, Pull)
		if duration == 30 && a.Incidents[0].Rest == nil {
			t.Error("the late crash has no rest evidence")
		}
	}
}

func TestALatePullDoesNotPromoteAnEarlierGroup(t *testing.T) {
	t.Parallel()
	// A knock at 10 s, flown on, then a lone wide pull at 20 s. The final group is
	// the pull alone, so the knock is not the incident that ends the arm.
	a := detect(t, lateLog(40, -1, spike{at: 20, g: 6, rows: 21}))
	wantClasses(t, a, Knock, Pull)
}

// A short tail after the last full window has no median of its own, so a single
// spike on the last sample must not refuse the inference.
func TestAOneSampleTailWindowDoesNotBypassTheMedian(t *testing.T) {
	t.Parallel()
	for _, duration := range []float64{30, 30.1, 30.07} {
		t.Run(strconv.FormatFloat(duration, 'f', -1, 64), func(t *testing.T) {
			t.Parallel()
			l := lateLog(duration, -1)
			z, _ := l.Column("acc_z")
			z.Data[l.Rows-1] = 1229
			wantClasses(t, detect(t, l), Crash)
		})
	}
}
