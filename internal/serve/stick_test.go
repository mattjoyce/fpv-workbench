package serve

import (
	"slices"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

// throttleLog is one still log with the given rcCommand throttle, a row each
// 20 ms, so two rows to a bin.
func throttleLog(info map[string]string, throttle ...int64) traces.Log {
	rows := len(throttle)
	clock := make([]int64, rows)
	for i := range clock {
		clock[i] = int64(i) * 20000
	}
	l := traces.Log{Index: 1, Rows: rows, Info: info, Columns: []traces.Column{
		{Name: "time_us", Type: traces.I64, Data: clock},
		{Name: "rc_throttle", Type: traces.I32, Data: throttle},
	}}
	for _, name := range []string{"rc_roll", "rc_pitch", "rc_yaw", "vbat", "current", "acc_x", "acc_y", "acc_z", "gyro_roll", "gyro_pitch", "gyro_yaw", "motor_0", "motor_1", "motor_2", "motor_3"} {
		l.Columns = append(l.Columns, traces.Column{Name: name, Type: traces.I32, Data: make([]int64, rows)})
	}
	return l
}

// The TIGHT profile's commands for a stick at idle, at 1500 and at the top. The
// last bin holds two commands, and its stick is the mean of the two sticks.
func TestBlackboxServesTheThrottleStickThroughTheCurve(t *testing.T) {
	t.Parallel()
	tight := map[string]string{"thr_mid": "44", "thr_expo": "35", "thr_hover": "35"}
	out := thin(t, throttleLog(tight, 1000, 1000, 1377, 1377, 2000, 2000, 1000, 2000))
	if got, want := floats(t, out, "thr"), []float64{1000, 1377, 2000, 1500}; !slices.Equal(got, want) {
		t.Errorf("thr = %v, want the command %v", got, want)
	}
	if got, want := floats(t, out, "thr_stick"), []float64{1000, 1500, 2000, 1500}; !slices.Equal(got, want) {
		t.Errorf("thr_stick = %v, want %v", got, want)
	}
}

func TestBlackboxWithoutACurveServesNoThrottleStick(t *testing.T) {
	t.Parallel()
	for name, info := range map[string]map[string]string{
		"no header": nil,
		"no hover":  {"thr_mid": "44", "thr_expo": "35"},
	} {
		out := thin(t, throttleLog(info, 1377, 1377))
		if _, ok := out["thr_stick"]; ok {
			t.Errorf("%s: served thr_stick", name)
		}
		if got := floats(t, out, "thr"); !slices.Equal(got, []float64{1377}) {
			t.Errorf("%s: thr = %v", name, got)
		}
	}
}
