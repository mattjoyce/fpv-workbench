package events

import (
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/radiolog"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

// radioLog makes a radio log with one row a second starting at startMs, with the
// flight mode text of each row.
func radioLog(startMs int64, modes ...string) traces.Log {
	var strs []string
	idx := map[string]int64{}
	tm := make([]int64, len(modes))
	data := make([]int64, len(modes))
	for i, m := range modes {
		if _, ok := idx[m]; !ok {
			idx[m] = int64(len(strs))
			strs = append(strs, m)
		}
		data[i] = idx[m]
		tm[i] = startMs + int64(i)*1000
	}
	return traces.Log{Index: 1, Rows: len(modes), Columns: []traces.Column{
		{Name: "time_ms", Type: traces.I64, Data: tm},
		{Name: "fm", Type: traces.I32, Strings: strs, Data: data},
	}}
}

func TestARadioLogWhoseEveryModeIsMarkedArmingDisabledNeverArmed(t *testing.T) {
	t.Parallel()
	if !radiolog.NeverArmed(radioLog(0, "AIR!", "AIR!", "AIR!")) {
		t.Error("a log of AIR! was armed")
	}
	for name, l := range map[string]traces.Log{
		"armed":                   radioLog(0, "AIR*", "AIR"),
		"armed then disarmed":     radioLog(0, "AIR!", "AIR", "AIR!"),
		"ready but never blocked": radioLog(0, "AIR*", "AIR*"),
		"no rows":                 radioLog(0),
		"no mode column":          {Rows: 3, Columns: []traces.Column{{Name: "time_ms", Type: traces.I64, Data: []int64{1, 2, 3}}}},
	} {
		if radiolog.NeverArmed(l) {
			t.Errorf("%s is not a blocked arm", name)
		}
	}
}

func TestModeChangesAreBetweenArmedRowsOnly(t *testing.T) {
	t.Parallel()
	got := FMChanges(radioLog(10_000, "ANGL*", "ANGL", "ANGL", "ACRO", "ACRO", "HOR", "HOR!", "ACRO*", "ACRO", "ACRO"))
	want := []FMChange{{AtMs: 13_000, From: "ANGL", To: "ACRO"}, {AtMs: 15_000, From: "ACRO", To: "HOR"}}
	if len(got) != len(want) {
		t.Fatalf("%+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%+v, want %+v", got[i], want[i])
		}
	}
}

func TestAnArmThatStartsInAnotherModeThanTheLastEndedInIsNotAChange(t *testing.T) {
	t.Parallel()
	if got := FMChanges(radioLog(0, "ANGL", "ANGL", "ANGL!", "ACRO", "ACRO")); len(got) != 0 {
		t.Errorf("%+v", got)
	}
}

func TestALogOfOneFlightModeHasNoChanges(t *testing.T) {
	t.Parallel()
	if got := FMChanges(radioLog(0, "AIR*", "AIR*", "AIR", "AIR", "AIR*")); len(got) != 0 {
		t.Errorf("%+v", got)
	}
}
