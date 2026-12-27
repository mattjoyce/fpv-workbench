package clean

import (
	"errors"
	"fmt"
	"math"
	"sort"

	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

// GyroSpan holds a validated, clip-clock-aligned sequence of gyro samples.
type GyroSpan struct {
	inner gyroSpan
}

// GyroSpanFromTrace converts a decoded cached blackbox trace into a GyroSpan
// shifted onto the clip clock by clipOffset seconds.
func GyroSpanFromTrace(l traces.Log, clipOffset float64) (GyroSpan, error) {
	if math.IsNaN(clipOffset) || math.IsInf(clipOffset, 0) {
		return GyroSpan{}, fmt.Errorf("non-finite clip offset %v", clipOffset)
	}
	clock, ok := l.Column("time_us")
	if !ok {
		return GyroSpan{}, errors.New("blackbox trace missing time_us column")
	}
	rollCol, okR := l.Column("gyro_roll")
	pitchCol, okP := l.Column("gyro_pitch")
	yawCol, okY := l.Column("gyro_yaw")
	if !okR || !okP || !okY {
		return GyroSpan{}, errors.New("blackbox trace missing gyro columns")
	}
	samples := make([]gyroSample, 0, l.Rows)
	var t0 int64
	first := true
	sorted := true
	const d2r = math.Pi / 180.0
	for row := range l.Rows {
		tu := clock.Data[row]
		gx, gy, gz := rollCol.Data[row], pitchCol.Data[row], yawCol.Data[row]
		if tu == traces.Missing || gx == traces.Missing || gy == traces.Missing || gz == traces.Missing {
			continue
		}
		if first {
			t0 = tu
			first = false
		}
		tClip := clipOffset + float64(tu-t0)/1e6
		if len(samples) > 0 && tClip < samples[len(samples)-1].T {
			sorted = false
		}
		samples = append(samples, gyroSample{
			T:  tClip,
			Gx: float64(gx) * d2r,
			Gy: float64(gy) * d2r,
			Gz: float64(gz) * d2r,
		})
	}
	if len(samples) < 2 {
		return GyroSpan{}, errors.New("too few gyro samples in trace")
	}
	if !sorted {
		sort.SliceStable(samples, func(i, j int) bool { return samples[i].T < samples[j].T })
	}
	return GyroSpan{inner: gyroSpan{
		Path:       "trace",
		ClipOffset: clipOffset,
		StartT:     samples[0].T,
		EndT:       samples[len(samples)-1].T,
		Samples:    samples,
	}}, nil
}
