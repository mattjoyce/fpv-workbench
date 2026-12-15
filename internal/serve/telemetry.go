package serve

import (
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/traces"
	"github.com/mattjoyce/fpv-workbench/internal/wire"
)

var bbColumns = map[string]string{"roll": "rc_roll", "pitch": "rc_pitch", "yaw": "rc_yaw", "thr": "rc_throttle", "v": "vbat", "a": "current", "ax": "acc_x", "ay": "acc_y", "az": "acc_z", "gr": "gyro_roll", "gp": "gyro_pitch", "gy": "gyro_yaw", "m0": "motor_0", "m1": "motor_1", "m2": "motor_2", "m3": "motor_3"}
var bbOutput = []string{"t", "thr", "roll", "pitch", "yaw", "v", "a", "g", "z", "gr", "gp", "gy", "mot"}

// thinBlackbox follows Python's float bins and plain running sums. Times are
// added from this request's fact, never cached with the evidence series.
func thinBlackbox(id, at string, l traces.Log) (map[string]any, error) {
	clock, ok := l.Column("time_us")
	if !ok {
		return nil, errors.New("blackbox has no clock")
	}
	cols := map[string]traces.Column{}
	for key, name := range bbColumns {
		c, ok := l.Column(name)
		if !ok {
			return nil, fmt.Errorf("blackbox has no %s", name)
		}
		cols[key] = c
	}
	if err := checkColumns(l); err != nil {
		return nil, err
	}
	out := map[string]any{"id": id}
	series := map[string][]float64{}
	for _, key := range bbOutput {
		series[key] = []float64{}
	}
	var first int64
	haveFirst := false
	cur, count := 0, 0
	sums := map[string]float64{}
	peak := float64(0)
	flush := func() {
		if count == 0 {
			return
		}
		n := float64(count)
		series["t"] = append(series["t"], wire.Round(instant(at)+float64(cur)*0.04, 3))
		for _, key := range []string{"thr", "roll", "pitch", "yaw", "gr", "gp", "gy", "mot"} {
			series[key] = append(series[key], math.RoundToEven(sums[key]/n))
		}
		for _, key := range []string{"v", "a"} {
			series[key] = append(series[key], wire.Round(sums[key]/n, 2))
		}
		series["g"] = append(series["g"], wire.Round(peak, 2))
		series["z"] = append(series["z"], wire.Round(sums["az"]/n/2048, 2))
	}
	for row := range l.Rows {
		values := map[string]float64{}
		valid := true
		for key, c := range cols {
			if c.Data[row] == traces.Missing {
				valid = false
				break
			}
			values[key] = float64(c.Data[row]) / math.Pow10(c.Decimals)
		}
		if !valid {
			continue
		}
		if !haveFirst {
			first = clock.Data[row]
			haveFirst = true
		}
		bin := int(float64(clock.Data[row]-first) / 1e6 / 0.04)
		if count > 0 && bin != cur {
			flush()
			count = 0
			sums = map[string]float64{}
			peak = 0
		}
		cur = bin
		count++
		for key, value := range values {
			sums[key] += value
		}
		sums["mot"] += (values["m0"] + values["m1"] + values["m2"] + values["m3"]) / 4
		ax, ay, az := values["ax"], values["ay"], values["az"]
		squared := float64(ax*ax) + float64(ay*ay) + float64(az*az)
		peak = math.Max(peak, math.Sqrt(squared)/2048)
	}
	flush()
	for _, key := range bbOutput {
		out[key] = series[key]
	}
	return out, nil
}
func radioSeries(id, at string, l traces.Log) (map[string]any, error) {
	if err := checkColumns(l); err != nil {
		return nil, err
	}
	clock, ok := l.Column("time_ms")
	if !ok {
		return nil, errors.New("radio has no clock")
	}
	placed, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return nil, err
	}
	_, offset := placed.Zone()
	ts := make([]float64, 0, l.Rows)
	for _, ms := range clock.Data {
		ts = append(ts, wire.Round(float64(ms-int64(offset)*1000)/1000, 2))
	}
	out := map[string]any{"id": id, "t": ts}
	for key, name := range map[string]string{"rq": "rqly", "rssi": "rss1", "tqly": "tqly", "pwr": "tpwr"} {
		c, ok := l.Column(name)
		values := make([]any, l.Rows)
		if ok {
			for i, v := range c.Data {
				if v != traces.Missing {
					values[i] = float64(v) / math.Pow10(c.Decimals)
				}
			}
		}
		out[key] = values
	}
	fm := make([]string, l.Rows)
	if c, ok := l.Column("fm"); ok {
		for i, v := range c.Data {
			if v < 0 || v >= int64(len(c.Strings)) {
				return nil, errors.New("invalid flight mode label")
			}
			fm[i] = c.Strings[v]
		}
	}
	out["fm"] = fm
	return out, nil
}
func checkColumns(l traces.Log) error {
	for _, c := range l.Columns {
		if len(c.Data) != l.Rows {
			return fmt.Errorf("column %s has wrong row count", c.Name)
		}
	}
	return nil
}
