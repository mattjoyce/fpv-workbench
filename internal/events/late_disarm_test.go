package events

import (
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

// lateLog rests after an impact at 10 s, with a delayed switch disarm.
func lateLog(duration, z float64) traces.Log {
	l := synthLog(duration, 1, z, spike{at: 10, g: 14.3, rows: 3})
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
