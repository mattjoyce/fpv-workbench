package align

import (
	"fmt"

	"github.com/mattjoyce/fpv-workbench/internal/radiolog"
	"github.com/mattjoyce/fpv-workbench/internal/throttlecurve"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

// The columns that carry the sticks, in the order of the axes.
var (
	radioSticks = [axes]string{"stick_roll", "stick_pitch", "stick_yaw", "stick_throttle"}
	boxSticks   = [axes]string{"rc_roll", "rc_pitch", "rc_yaw", "rc_throttle"}
)

// sticks reads the named columns of a log as float series, leaving out the rows
// in which any of them has no reading. origin is the clock of the log's row
// zero, whether or not that row is kept, since placements count from row zero.
func sticks(l traces.Log, clock string, names [axes]string, scale float64) (t []float64, v [axes][]float64, origin float64, err error) {
	tc, ok := l.Column(clock)
	switch {
	case !ok:
		return nil, v, 0, fmt.Errorf("no %s column", clock)
	case len(tc.Data) == 0:
		return nil, v, 0, fmt.Errorf("the %s column has no rows", clock)
	}
	origin = float64(tc.Data[0]) / scale
	var cols [axes]traces.Column
	for a, name := range names {
		if cols[a], ok = l.Column(name); !ok {
			return nil, v, 0, fmt.Errorf("no %s column", name)
		}
	}
	for i := range tc.Data {
		missing := false
		for a := range cols {
			if cols[a].Data[i] == traces.Missing {
				missing = true
			}
		}
		if missing {
			continue
		}
		t = append(t, float64(tc.Data[i])/scale)
		for a := range cols {
			v[a] = append(v[a], float64(cols[a].Data[i]))
		}
	}
	return t, v, origin, nil
}

// newPair puts the sticks of a radio log and a blackbox log on one scale. The
// radio clock is taken relative to its row zero, so the numbers stay small, and
// the blackbox's first frame is its row zero: a shift is measured between the
// two rows a placement is reported from, even when the first rows of either log
// have a stick with no reading and are left out of the fit. The blackbox
// rcCommand is centred on zero and its yaw has the opposite sign of the stick,
// as the legacy matcher found. Its throttle has been through the craft's
// throttle curve, so the radio's is taken through the same one.
func newPair(radio, box traces.Log) (*pair, error) {
	rt, rad, first, err := sticks(radio, "time_ms", radioSticks, 1000)
	if err != nil {
		return nil, fmt.Errorf("radio log: %w", err)
	}
	bt, bb, bt0, err := sticks(box, "time_us", boxSticks, 1e6)
	if err != nil {
		return nil, fmt.Errorf("blackbox log: %w", err)
	}
	if len(rt) < minOverlap || len(bt) < 2 {
		return nil, fmt.Errorf("too few rows to compare (%d radio, %d blackbox)", len(rt), len(bt))
	}
	for i := range rt {
		rt[i] -= first
	}
	for i := range bb[yaw] {
		bb[yaw][i] = -bb[yaw][i]
	}
	for _, a := range []int{roll, pitch, yaw} {
		for i := range bb[a] {
			bb[a][i] += 1500
		}
	}
	// A log whose header states no curve has its stick compared as it is.
	if c, ok := throttlecurve.FromLog(box); ok {
		for i := range rad[throttle] {
			rad[throttle][i] = c.Command(rad[throttle][i])
		}
	}
	p := &pair{rt: rt, rad: rad, bt: bt, bt0: bt0, bb: bb}
	movLo, movHi := 0, len(rt)
	if lo, hi, ok := radiolog.ArmedWindow(radio); ok {
		if tc, okT := radio.Column("time_ms"); okT && hi <= len(tc.Data) {
			armedStart := float64(tc.Data[lo])/1000 - first
			armedEnd := float64(tc.Data[hi-1])/1000 - first
			if armedStart > searchSpan/2 {
				p.center = armedStart
			}
			if aLo, aHi := window(rt, armedStart, armedEnd); aHi-aLo >= minOverlap {
				movLo, movHi = aLo, aHi
			}
		}
	}
	for a := range axes {
		p.moving[a] = std(rad[a][movLo:movHi]) >= stickMoves && std(bb[a]) >= stickMoves
	}
	return p, nil
}
