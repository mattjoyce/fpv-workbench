package events

import (
	"math"
	"sort"

	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

// RestEvidence describes the uninterrupted interval after settling, through the
// clean log end. ZMinG and ZMaxG bound window medians, not individual samples.
// GyroMaxDPS is the largest window RMS rotation, absent without complete gyros.
type RestEvidence struct {
	StartS      float64  `json:"start_s"`
	DurationS   float64  `json:"duration_s"`
	ZMinG       float64  `json:"z_min_g"`
	ZMaxG       float64  `json:"z_max_g"`
	ThrottleMax int      `json:"throttle_max"`
	GyroMaxDPS  *float64 `json:"gyro_max_dps,omitempty"`
}

// rest requires every window to be inverted or still and not upright. An
// upright quiet touchdown remains subject to the existing landing rule. Missing
// readings and clock gaps cannot prove continuity. Window medians tolerate motor
// vibration without hiding a resumed throttle command.
func (s series) rest(jolt float64, p Params) *RestEvidence {
	start := sort.SearchFloat64s(s.t, jolt+p.SettleS)
	n := len(s.t)
	if start == n || s.t[n-1]-s.t[start] < p.RestWindowS {
		return nil
	}
	r := &RestEvidence{StartS: round(s.t[start], 3), DurationS: round(s.t[n-1]-s.t[start], 3), ZMinG: math.Inf(1), ZMaxG: math.Inf(-1)}
	gyroMax, haveGyro := 0.0, len(s.gyro) == n
	for a := start; a < n; {
		b := a + 1
		for b < n && s.t[b]-s.t[a] < p.RestWindowS {
			b++
		}
		// A tail shorter than a window is judged with the last full window, so that
		// its few samples get a median and not their own spike.
		if b < n && s.t[n-1]-s.t[b] < p.RestWindowS {
			b = n
		}
		sumGyro, gyroOK := 0.0, haveGyro
		for i := a; i < b; i++ {
			if math.IsNaN(s.acc[i]) || math.IsNaN(s.z[i]) || s.throttle[i] == traces.Missing || s.throttle[i] != p.ZeroThrottle {
				return nil
			}
			if i > 0 && (s.t[i] <= s.t[i-1] || s.t[i]-s.t[i-1] > p.RestGapS) {
				return nil
			}
			r.ThrottleMax = max(r.ThrottleMax, s.throttle[i])
			if haveGyro && !math.IsNaN(s.gyro[i]) {
				sumGyro += s.gyro[i] * s.gyro[i]
			} else {
				gyroOK = false
			}
		}
		z := median(s.z[a:b])
		if z > p.UprightG {
			return nil
		}
		rms := math.Sqrt(sumGyro / float64(b-a))
		still := gyroOK && rms <= p.StillGyroDPS && math.Abs(median(s.acc[a:b])-1) <= p.StillAccelG
		if z >= -p.UprightG && !still {
			return nil
		}
		haveGyro = gyroOK
		gyroMax = max(gyroMax, rms)
		r.ZMinG = min(r.ZMinG, z)
		r.ZMaxG = max(r.ZMaxG, z)
		a = b
	}
	r.ZMinG, r.ZMaxG = round(r.ZMinG, 3), round(r.ZMaxG, 3)
	if haveGyro {
		v := round(gyroMax, 1)
		r.GyroMaxDPS = &v
	}
	return r
}

// readGyro keeps missing rotation distinct from zero rotation.
func readGyro(l traces.Log) []float64 {
	gr, okR := l.Column("gyro_roll")
	gp, okP := l.Column("gyro_pitch")
	gy, okY := l.Column("gyro_yaw")
	if !okR || !okP || !okY {
		return nil
	}
	gyro := make([]float64, l.Rows)
	for i := range l.Rows {
		gyro[i] = math.NaN()
		if gr.Data[i] != traces.Missing && gp.Data[i] != traces.Missing && gy.Data[i] != traces.Missing {
			r, pt, y := float64(gr.Data[i]), float64(gp.Data[i]), float64(gy.Data[i])
			gyro[i] = math.Sqrt(r*r + pt*pt + y*y)
		}
	}
	return gyro
}
