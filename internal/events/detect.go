package events

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"

	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

// Method names the detector. A change of the rules gives a new number, so an
// event says which rules found it.
const Method = "accelerometer-jolts/2"

// Params are every threshold the detector reads. They are a value, and each event
// carries the copy that found it, so a changed threshold is visible in the output
// and not a thing to remember.
type Params struct {
	// JoltG is the total acceleration, in g, over which a peak is a jolt.
	JoltG float64 `json:"jolt_g"`
	// PeakSeparationS is how far apart, in seconds, two jolts of one arm must be:
	// the stronger of two nearer than this is the jolt, and the other is its echo.
	PeakSeparationS float64 `json:"peak_separation_s"`
	// GroupS is how close, in seconds, jolts must be to be one incident.
	GroupS float64 `json:"group_s"`
	// ArmEndS is how close, in seconds, the arm must end to the last jolt for that
	// incident to be how the arm ended without continuous rest evidence.
	ArmEndS float64 `json:"arm_end_s"`
	// SettleS bounds the impact and pilot throttle-cut transient, not the wait to disarm.
	SettleS float64 `json:"settle_s"`
	// RestWindowS is the duration of each attitude and stillness window.
	RestWindowS float64 `json:"rest_window_s"`
	// RestGapS is the largest allowed gap between samples in a rest interval.
	RestGapS float64 `json:"rest_gap_s"`
	// StillGyroDPS and StillAccelG bound window RMS rotation and departure from 1 g.
	StillGyroDPS float64 `json:"still_gyro_dps"`
	StillAccelG  float64 `json:"still_accel_g"`
	// ZeroThrottle is the raw rcCommand throttle at zero stick.
	ZeroThrottle int `json:"zero_throttle"`
	// TakeoffS is the window at the start of an arm in which a jolt is a bump on
	// takeoff.
	TakeoffS float64 `json:"takeoff_s"`
	// PullWidthMs is the width, in milliseconds at half the peak, over which a
	// jolt is a pull. Impacts on 12-12 were 2 to 66 ms wide.
	PullWidthMs int `json:"pull_width_ms"`
	// WidthFloorG is the lowest the half-peak line is put, in g, so a weak peak is
	// not measured at a line in the noise.
	WidthFloorG float64 `json:"width_floor_g"`
	// UprightG is the z acceleration, in g, over which the craft is upright, and
	// under the negative of which it is inverted. Between the two it is tipped.
	UprightG float64 `json:"upright_g"`
	// AttitudeSamples is how many rows at each end of an arm are taken, by their
	// median, for its starting and ending attitude.
	AttitudeSamples int `json:"attitude_samples"`
	// CountsPerG converts the raw accelerometer counts to g.
	CountsPerG float64 `json:"counts_per_g"`
}

// DefaultParams retain the original jolt thresholds and add post-impact rest
// evidence for a delayed disarm. ArmEndS remains four seconds.
func DefaultParams() Params {
	return Params{JoltG: 4, PeakSeparationS: 1, GroupS: 2, ArmEndS: 4, TakeoffS: 2, PullWidthMs: 150,
		SettleS: 2, RestWindowS: 0.25, RestGapS: 0.1, StillGyroDPS: 20, StillAccelG: 0.2, ZeroThrottle: 1000,
		WidthFloorG: 2, UprightG: 0.5, AttitudeSamples: 50, CountsPerG: 2048}
}

func (p Params) valid() error {
	switch {
	case p.JoltG <= 0, p.CountsPerG <= 0, p.AttitudeSamples < 1, p.PullWidthMs < 0,
		p.SettleS < 0, p.RestWindowS <= 0, p.RestGapS <= 0, p.StillGyroDPS <= 0, p.StillAccelG <= 0, p.ZeroThrottle < 0,
		p.PeakSeparationS < 0, p.GroupS < 0, p.ArmEndS < 0, p.TakeoffS < 0, p.WidthFloorG < 0, p.UprightG < 0:
		return fmt.Errorf("the thresholds %+v are not usable", p)
	}
	return nil
}

// Attitude is how a craft lies, by its z acceleration.
type Attitude string

// The attitudes.
const (
	Upright  Attitude = "upright"
	Tipped   Attitude = "tipped"
	Inverted Attitude = "inverted"
)

func (p Params) attitude(z float64) Attitude {
	switch {
	case z > p.UprightG:
		return Upright
	case z < -p.UprightG:
		return Inverted
	}
	return Tipped
}

// Jolt is one peak of total acceleration over the threshold.
type Jolt struct {
	// OffsetS is the peak's time since the log's first frame, and G its total
	// acceleration in g, both at full precision: they are rounded where an event is
	// made, so that the grouping is judged on what was measured.
	OffsetS float64 `json:"offset_s"`
	G       float64 `json:"g"`
	// WidthMs is how long the acceleration stayed over half the peak around it.
	WidthMs  int `json:"width_ms"`
	Throttle int `json:"throttle"`
}

// Incident is one or more jolts within the grouping time of each other, and what
// the detector makes of them.
type Incident struct {
	Class Class `json:"class"`
	// Jolts are in time order. Peak is the index of the strongest of them.
	Jolts []Jolt `json:"jolts"`
	Peak  int    `json:"peak"`
	// EndedS is how long after the last jolt the arm ended, for the incident that
	// ends an arm.
	EndedS *float64      `json:"ended_s,omitempty"`
	Rest   *RestEvidence `json:"rest,omitempty"`
}

// OffsetS is the time of an incident's first jolt. Anam's events of 12-12 sit
// at it (see the test against them).
func (i Incident) OffsetS() float64 { return i.Jolts[0].OffsetS }

// Arm is what the detector found in one blackbox log, which is one arm.
type Arm struct {
	// DurationS is the log's length in seconds, as the time column gives it.
	DurationS float64  `json:"duration_s"`
	Start     Attitude `json:"start"`
	End       Attitude `json:"end"`
	// StartZ and EndZ are the medians of the z acceleration, in g, they were judged
	// by.
	StartZ float64 `json:"start_z_g"`
	EndZ   float64 `json:"end_z_g"`
	// Turtle is true for an arm that started inverted.
	Turtle bool `json:"turtle"`
	// Mode is the armed flight mode the log spent most rows in, "unknown" when the
	// log has no mode column.
	Mode string `json:"mode"`
	// Modes lists every armed flight mode flown for at least minModeDurationS in
	// canonical order (angle, horizon, acro), falling back to [Mode] for shorter
	// arms and nil when Mode is "unknown".
	Modes []string `json:"modes,omitempty"`
	// EndVolts is the median pack voltage over the last rows, zero when the log has
	// no voltage.
	EndVolts float64 `json:"end_volts,omitempty"`
	// Complete is whether the log ended cleanly, as its header says; nil when the
	// cache holds no word on it.
	Complete *bool `json:"complete,omitempty"`
	// Incidents are not in the report with the arm: each is an event of its own.
	Incidents []Incident `json:"-"`
}

// ErrUnusable means a log has no accelerometer or no clock that advances, so
// nothing can be said of it. It is a result for that log, not a stop.
var ErrUnusable = errors.New("the log cannot be read for events")

// series is the columns Detect reads, as floats.
type series struct {
	t, acc, z []float64 // seconds since the first frame, total g, z g (NaN where missing)
	throttle  []int
	gyro      []float64
	vbat      []float64
	mode      []int64
	modeNames []string
}

func read(l traces.Log, p Params) (series, error) {
	tc, okT := l.Column("time_us")
	ax, okX := l.Column("acc_x")
	ay, okY := l.Column("acc_y")
	az, okZ := l.Column("acc_z")
	if !okT || !okX || !okY || !okZ || l.Rows < 2 {
		return series{}, fmt.Errorf("%w: it has no time or accelerometer columns, or fewer than two rows", ErrUnusable)
	}
	n := l.Rows
	s := series{t: make([]float64, n), acc: make([]float64, n), z: make([]float64, n), throttle: make([]int, n)}
	for i := range n {
		s.throttle[i] = traces.Missing
		s.acc[i] = math.NaN()
		if tc.Data[i] == traces.Missing {
			return series{}, fmt.Errorf("%w: row %d has no time", ErrUnusable, i)
		}
		s.t[i] = float64(tc.Data[i]-tc.Data[0]) / 1e6
		if i > 0 && s.t[i] < s.t[i-1] {
			return series{}, fmt.Errorf("%w: the time column goes backwards at row %d", ErrUnusable, i)
		}
		x, y, z := ax.Data[i], ay.Data[i], az.Data[i]
		s.z[i] = math.NaN()
		if z != traces.Missing {
			s.z[i] = float64(z) / p.CountsPerG
		}
		if x == traces.Missing || y == traces.Missing || z == traces.Missing {
			continue // a row with no reading has no jolt
		}
		s.acc[i] = math.Sqrt(float64(x)*float64(x)+float64(y)*float64(y)+float64(z)*float64(z)) / p.CountsPerG
	}
	if s.t[n-1] <= 0 {
		return series{}, fmt.Errorf("%w: the clock does not advance", ErrUnusable)
	}
	if c, ok := l.Column("rc_throttle"); ok {
		for i := range n {
			if c.Data[i] != traces.Missing {
				s.throttle[i] = int(c.Data[i])
			}
		}
	}
	s.gyro = readGyro(l)
	if c, ok := l.Column("vbat"); ok {
		s.vbat = make([]float64, n)
		scale := math.Pow10(c.Decimals)
		for i := range n {
			s.vbat[i] = math.NaN()
			if c.Data[i] != traces.Missing {
				s.vbat[i] = float64(c.Data[i]) / scale
			}
		}
	}
	if c, ok := l.Column("flight_mode"); ok {
		s.mode, s.modeNames = c.Data, c.Strings
	}
	return s, nil
}

// median of the finite values of v, NaN when there are none.
func median(v []float64) float64 {
	x := make([]float64, 0, len(v))
	for _, f := range v {
		if !math.IsNaN(f) {
			x = append(x, f)
		}
	}
	if len(x) == 0 {
		return math.NaN()
	}
	slices.Sort(x)
	if len(x)%2 == 1 {
		return x[len(x)/2]
	}
	return (x[len(x)/2-1] + x[len(x)/2]) / 2
}

// Detect finds the jolts of one arm, groups them into incidents and says how the
// arm began and ended. It is a pure function of the log and the thresholds.
func Detect(l traces.Log, p Params) (Arm, error) {
	if err := p.valid(); err != nil {
		return Arm{}, err
	}
	s, err := read(l, p)
	if err != nil {
		return Arm{}, err
	}
	n := len(s.t)
	k := min(p.AttitudeSamples, n)
	zs, ze := median(s.z[:k]), median(s.z[n-k:])
	if math.IsNaN(zs) || math.IsNaN(ze) {
		return Arm{}, fmt.Errorf("%w: it has no z acceleration at its ends", ErrUnusable)
	}
	mode, modes := s.armedModes()
	arm := Arm{DurationS: s.t[n-1], Start: p.attitude(zs), End: p.attitude(ze), StartZ: round(zs, 3), EndZ: round(ze, 3),
		Turtle: zs < -p.UprightG, Mode: mode, Modes: modes, Incidents: []Incident{}}
	if c, ok := l.Info["clean_end"]; ok {
		clean := c == "true"
		arm.Complete = &clean
	}
	if len(s.vbat) > 0 {
		if v := median(s.vbat[n-k:]); !math.IsNaN(v) {
			arm.EndVolts = round(v, 2)
		}
	}
	jolts := s.jolts(p)
	if len(jolts) == 0 {
		return arm, nil
	}
	arm.Incidents = classify(arm, jolts, s.t[n-1], p)
	if !arm.Turtle && arm.Complete != nil && *arm.Complete {
		last := jolts[len(jolts)-1].OffsetS
		// The final group is the jolts that classify groups with the last one. A pull
		// in it is an incident of its own but does not stop the impact before it from
		// being the incident that ends the arm.
		first := len(jolts) - 1
		for first > 0 && jolts[first].OffsetS-jolts[first-1].OffsetS < p.GroupS {
			first--
		}
		for i := range arm.Incidents {
			inc := &arm.Incidents[i]
			if inc.Class != Knock && inc.Class != Takeoff || inc.Jolts[len(inc.Jolts)-1].OffsetS < jolts[first].OffsetS {
				continue
			}
			if rest := s.rest(last, p); rest != nil && arm.End != Upright {
				gap := arm.DurationS - last
				inc.Class, inc.EndedS, inc.Rest = Crash, &gap, rest
			}
		}
	}
	return arm, nil
}

// minModeDurationS is the shortest time an arm must spend in a flight mode for
// that mode to be reported as flown, filtering out brief transits across the
// middle position of a three-position switch.
const minModeDurationS = 1.0

// armedModes returns the armed flight mode with most rows (ties to angle,
// horizon, acro) and every armed mode flown for at least minModeDurationS. A
// short arm whose dominant mode lasted less than minModeDurationS still reports
// that dominant mode. A log with no mode column, or one never armed in a mode
// it names, returns "unknown" and nil.
func (s series) armedModes() (string, []string) {
	if len(s.mode) == 0 {
		return "unknown", nil
	}
	counts := map[string]int{}
	durs := map[string]float64{}
	for i, m := range s.mode {
		if m < 0 || int(m) >= len(s.modeNames) {
			continue
		}
		name := s.modeNames[m]
		if name == "disarmed" {
			continue
		}
		counts[name]++
		if i+1 < len(s.t) {
			durs[name] += s.t[i+1] - s.t[i]
		}
	}
	order := []string{"angle", "horizon", "acro"}
	best := "unknown"
	for _, name := range order {
		if counts[name] > counts[best] {
			best = name
		}
	}
	if best == "unknown" {
		return "unknown", nil
	}
	var modes []string
	for _, name := range order {
		if durs[name] >= minModeDurationS {
			modes = append(modes, name)
		}
	}
	if len(modes) == 0 {
		modes = []string{best}
	}
	return best, modes
}

// jolts finds the peaks over the threshold, strongest first, keeping one only
// when it is more than the separation from every one already kept. They come back
// in time order.
func (s series) jolts(p Params) []Jolt {
	var cand []int
	for i, a := range s.acc {
		if a >= p.JoltG {
			cand = append(cand, i)
		}
	}
	slices.SortStableFunc(cand, func(a, b int) int { return cmp.Compare(s.acc[b], s.acc[a]) })
	var kept []int
	for _, i := range cand {
		if !slices.ContainsFunc(kept, func(j int) bool { return math.Abs(s.t[i]-s.t[j]) <= p.PeakSeparationS }) {
			kept = append(kept, i)
		}
	}
	slices.Sort(kept)
	out := make([]Jolt, len(kept))
	for j, i := range kept {
		out[j] = Jolt{OffsetS: s.t[i], G: s.acc[i], WidthMs: s.width(i, p), Throttle: s.throttle[i]}
	}
	return out
}

// width is how many milliseconds the total acceleration stays over half the peak
// around it, and over the floor.
func (s series) width(i int, p Params) int {
	lim := math.Max(p.WidthFloorG, s.acc[i]/2)
	a, b := i, i
	for a > 0 && s.acc[a-1] > lim {
		a--
	}
	for b < len(s.acc)-1 && s.acc[b+1] > lim {
		b++
	}
	return int(math.RoundToEven((s.t[b] - s.t[a]) * 1000))
}

// classify groups the jolts, which are in time order, into incidents and gives
// each its class. A jolt wider than a pull's width is a pull and an event of its
// own, but it is grouped with its neighbours and counts in deciding which incident
// ends the arm, as it did in the script. In a turtle arm every jolt is the flip.
func classify(arm Arm, jolts []Jolt, endS float64, p Params) []Incident {
	last := len(jolts) - 1
	// incidentEnd[i] is the last jolt of the incident jolt i is in: a jolt less than
	// the grouping time before the next is in the next one's incident.
	incidentEnd := make([]int, len(jolts))
	for i := last; i >= 0; i-- {
		incidentEnd[i] = i
		if i < last && jolts[i+1].OffsetS-jolts[i].OffsetS < p.GroupS {
			incidentEnd[i] = incidentEnd[i+1]
		}
	}
	var out []Incident
	for i := 0; i < len(jolts); {
		end := incidentEnd[i]
		group := jolts[i : end+1]
		var rest []Jolt
		for _, j := range group {
			if j.WidthMs > p.PullWidthMs && !arm.Turtle {
				out = append(out, Incident{Class: Pull, Jolts: []Jolt{j}})
				continue
			}
			rest = append(rest, j)
		}
		i = end + 1
		if len(rest) == 0 {
			continue
		}
		inc := Incident{Jolts: rest}
		for k, j := range rest {
			if j.G > rest[inc.Peak].G {
				inc.Peak = k
			}
		}
		switch lastJolt := jolts[end]; {
		case arm.Turtle:
			inc.Class = TurtleFlip
		case end == last && endS-lastJolt.OffsetS < p.ArmEndS:
			gap := endS - lastJolt.OffsetS
			inc.EndedS = &gap
			inc.Class = Crash
			if arm.End == Upright {
				inc.Class = Landing
			}
		case rest[0].OffsetS < p.TakeoffS:
			inc.Class = Takeoff
		default:
			inc.Class = Knock
		}
		out = append(out, inc)
	}
	slices.SortStableFunc(out, func(a, b Incident) int { return cmp.Compare(a.OffsetS(), b.OffsetS()) })
	return out
}

// round rounds v to places decimals as Python's round does, by the shortest
// decimal that reads back as v, which differs from math.Round on values such as
// 2.675.
func round(v float64, places int) float64 {
	r, err := strconv.ParseFloat(strconv.FormatFloat(v, 'f', places, 64), 64)
	if err != nil || math.IsNaN(r) {
		return v
	}
	if r == 0 {
		return 0 // not negative zero
	}
	return r
}
