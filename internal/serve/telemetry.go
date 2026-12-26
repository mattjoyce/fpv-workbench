package serve

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/throttlecurve"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
	"github.com/mattjoyce/fpv-workbench/internal/wire"
)

var bbColumns = map[string]string{"roll": "rc_roll", "pitch": "rc_pitch", "yaw": "rc_yaw", "thr": "rc_throttle", "v": "vbat", "a": "current", "ax": "acc_x", "ay": "acc_y", "az": "acc_z", "gr": "gyro_roll", "gp": "gyro_pitch", "gy": "gyro_yaw", "m0": "motor_0", "m1": "motor_1", "m2": "motor_2", "m3": "motor_3"}

// stickSeries is served only for a log whose header states a throttle curve.
const stickSeries = "thr_stick"

var bbOutput = []string{"t", "thr", "roll", "pitch", "yaw", "v", "a", "g", "z", "gr", "gp", "gy", "mot", "m0", "m1", "m2", "m3"}

// thinBlackbox follows Python's float bins and compensated sums. Times are
// added from this request's fact, never cached with the evidence series.
func thinBlackbox(id, at string, l traces.Log) (map[string]any, error) {
	if err := checkColumns(l); err != nil {
		return nil, err
	}
	clock, ok := l.Column("time_us")
	if !ok {
		return nil, errors.New("blackbox has no clock")
	}
	cols, err := blackboxColumns(l)
	if err != nil {
		return nil, err
	}
	series := map[string][]float64{}
	for _, key := range bbOutput {
		series[key] = []float64{}
	}
	erpm := erpmColumns(l)
	var eser *[4][]any
	if erpm != nil {
		eser = &[4][]any{{}, {}, {}, {}}
	}
	// thr is the throttle the craft was told. Where the log states a throttle
	// curve, thr_stick is also served: the stick that commanded it, undone row by
	// row before the bin's mean.
	curve, curved := throttlecurve.FromLog(l)
	if curved {
		series[stickSeries] = []float64{}
	}
	state := blackboxBin{sums: map[string]floatSum{}}
	var first int64
	haveFirst := false
	for row := range l.Rows {
		values, valid := blackboxValues(cols, row)
		if !valid {
			continue
		}
		if !haveFirst {
			first = clock.Data[row]
			haveFirst = true
		}
		bin := int(float64(clock.Data[row]-first) / 1e6 / 0.04)
		if state.count > 0 && bin != state.bin {
			state.flush(series, eser, at)
			state = blackboxBin{sums: map[string]floatSum{}}
		}
		state.bin = bin
		if curved {
			values[stickSeries] = curve.Stick(values["thr"])
		}
		state.add(values)
		state.addERPM(erpm, row)
	}
	state.flush(series, eser, at)
	return blackboxAnswer(id, l, series, eser, erpm), nil
}

// blackboxAnswer is the body of /api/bb: the binned series, and what is served
// only when the log has it.
func blackboxAnswer(id string, l traces.Log, series map[string][]float64, eser *[4][]any, erpm []traces.Column) map[string]any {
	out := map[string]any{"id": id}
	for key, v := range series {
		out[key] = v
	}
	if eser != nil {
		for i, e := range eser {
			out["e"+strconv.Itoa(i)] = e
		}
		out["e_unit"] = erpm[0].Unit
	}
	if poles := motorPoles(l); poles > 0 {
		out["poles"] = poles
	}
	return out
}

// erpmColumns returns the four eRPM columns, or nil when the log lacks any of
// them (a firmware without bidirectional DShot logs none). The page then falls
// back to the motor command.
func erpmColumns(l traces.Log) []traces.Column {
	cols := make([]traces.Column, 0, 4)
	for i := range 4 {
		c, ok := l.Column("erpm_" + strconv.Itoa(i))
		if !ok {
			return nil
		}
		cols = append(cols, c)
	}
	return cols
}

// motorPoles reads the log's motor_poles header: an even count of magnet
// poles, so that poles/2 pole pairs turn eRPM into shaft rotation. Anything
// else (absent, text, odd, under 2) is 0, and the page does not guess one.
func motorPoles(l traces.Log) int {
	n, err := strconv.Atoi(l.Info["motor_poles"])
	if err != nil || n < 2 || n%2 != 0 {
		return 0
	}
	return n
}
func blackboxColumns(l traces.Log) (map[string]traces.Column, error) {
	cols := map[string]traces.Column{}
	for key, name := range bbColumns {
		c, ok := l.Column(name)
		if !ok {
			return nil, fmt.Errorf("blackbox has no %s", name)
		}
		cols[key] = c
	}
	return cols, nil
}
func blackboxValues(cols map[string]traces.Column, row int) (map[string]float64, bool) {
	values := map[string]float64{}
	for key, c := range cols {
		if c.Data[row] == traces.Missing {
			return nil, false
		}
		values[key] = float64(c.Data[row]) / math.Pow10(c.Decimals)
	}
	return values, true
}

// floatSum follows CPython 3.12 builtin_sum for float inputs.
type floatSum struct {
	sum, compensation float64
}

func (s floatSum) add(x float64) floatSum {
	t := s.sum + x
	if math.Abs(s.sum) >= math.Abs(x) {
		s.compensation += (s.sum - t) + x
	} else {
		s.compensation += (x - t) + s.sum
	}
	s.sum = t
	return s
}

func (s floatSum) total() float64 {
	// A zero correction can lose a negative zero's sign. A nonfinite one can
	// turn an infinite or overflowed sum into NaN.
	if s.compensation != 0 && !math.IsInf(s.compensation, 0) && !math.IsNaN(s.compensation) {
		return s.sum + s.compensation
	}
	return s.sum
}

type blackboxBin struct {
	bin, count int
	sums       map[string]floatSum
	peak       float64
	// The eRPM readings of the bin: a reading of 0 (or none) is no telemetry
	// and is left out of the mean.
	erpm  [4]floatSum
	erpmN [4]int
}

func (b *blackboxBin) addERPM(cols []traces.Column, row int) {
	for i, c := range cols {
		if v := c.Data[row]; v != traces.Missing && v > 0 {
			b.erpm[i] = b.erpm[i].add(float64(v) / math.Pow10(c.Decimals))
			b.erpmN[i]++
		}
	}
}

func (b *blackboxBin) add(values map[string]float64) {
	b.count++
	for key, value := range values {
		b.sums[key] = b.sums[key].add(value)
	}
	b.sums["mot"] = b.sums["mot"].add((values["m0"] + values["m1"] + values["m2"] + values["m3"]) / 4)
	ax, ay, az := values["ax"], values["ay"], values["az"]
	squared := float64(ax*ax) + float64(ay*ay) + float64(az*az)
	b.peak = math.Max(b.peak, math.Sqrt(squared)/2048)
}
func (b *blackboxBin) flush(series map[string][]float64, eser *[4][]any, at string) {
	if b.count == 0 {
		return
	}
	n := float64(b.count)
	series["t"] = append(series["t"], wire.Round(instant(at)+float64(b.bin)*0.04, 3))
	for _, key := range []string{"thr", "roll", "pitch", "yaw", "gr", "gp", "gy", "mot", "m0", "m1", "m2", "m3"} {
		series[key] = append(series[key], math.RoundToEven(b.sums[key].total()/n))
	}
	for _, key := range []string{"v", "a"} {
		series[key] = append(series[key], wire.Round(b.sums[key].total()/n, 2))
	}
	if stick, ok := series[stickSeries]; ok {
		series[stickSeries] = append(stick, math.RoundToEven(b.sums[stickSeries].total()/n))
	}
	series["g"] = append(series["g"], wire.Round(b.peak, 2))
	series["z"] = append(series["z"], wire.Round(b.sums["az"].total()/n/2048, 2))
	if eser != nil {
		for i := range eser {
			if b.erpmN[i] == 0 {
				eser[i] = append(eser[i], nil)
				continue
			}
			eser[i] = append(eser[i], wire.Round(b.erpm[i].total()/float64(b.erpmN[i]), 2))
		}
	}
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
