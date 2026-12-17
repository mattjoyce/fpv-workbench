// Package quality bins cached traces on their source clock without doing I/O.
package quality

import (
	"errors"
	"fmt"
	"math"
	"strconv"

	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

// Schema names the time-free lanes contract.
const Schema = "workbench.lanes/1"

// ErrClock marks a trace whose clock goes backwards or spans over twelve days.
var ErrClock = errors.New("lanes clock decreases or exceeds twelve days")

// Lane holds raw per-second values. Nil entries mean no reading. Lo and Hi
// guide display only. Bad is low, high or none, the direction of concern.
type Lane struct {
	Key   string     `json:"key"`
	Label string     `json:"label"`
	Unit  string     `json:"unit"`
	Lo    float64    `json:"lo"`
	Hi    float64    `json:"hi"`
	Bad   string     `json:"bad"`
	V     []*float64 `json:"v"`
}

type spec struct {
	key, column, label, unit, bad string
	lo, hi                        float64
	op                            string
	scale, offset                 float64
}

var radio = []spec{
	{"rx_lq_min", "rqly", "RX link quality", "%", "low", 0, 100, "min", 1, 0},
	{"rx_rssi_min", "rss1", "RX signal", "dBm", "low", -120, -30, "min", 1, 0},
	{"rx_snr_min", "rsnr", "RX signal to noise", "dB", "low", -20, 20, "min", 1, 0},
	{"tx_lq_min", "tqly", "TX link quality", "%", "low", 0, 100, "min", 1, 0},
	{"tx_rssi_min", "trss", "TX signal", "dBm", "low", -120, -30, "min", 1, 0},
	{"tx_power_max", "tpwr", "TX power", "mW", "none", 0, 1000, "max", 1, 0},
}
var blackbox = []spec{
	{"throttle_mean", "rc_throttle", "Throttle", "%", "none", 0, 100, "mean", 10, 1000},
	{"current_mean", "current", "Current", "A", "none", 0, 100, "mean", 1, 0},
	{"vbat_min", "vbat", "Battery voltage", "V", "none", 0, 26, "min", 1, 0},
	{"acc_z_mean", "acc_z", "Z acceleration", "g", "none", -8, 8, "mean", 2048, 0},
}

// Bin returns one lane per available column. Second n contains samples in
// [n,n+1) from the first sample, including a final partial second. Missing
// cells are skipped independently per lane. It never modifies the input.
func Bin(kind string, log traces.Log) ([]Lane, error) {
	specs, clock, ticks := radio, "time_ms", int64(1000)
	switch kind {
	case traces.KindRadio:
	case traces.KindBlackbox:
		specs, clock, ticks = blackbox, "time_us", 1000000
	default:
		return nil, fmt.Errorf("unsupported lanes kind %q", kind)
	}
	t, ok := log.Column(clock)
	if !ok || len(t.Data) == 0 {
		return []Lane{}, nil
	}
	bins, err := clockBins(t.Data, ticks)
	if err != nil {
		return nil, err
	}
	out := make([]Lane, 0, len(specs))
	for _, s := range specs {
		c, ok := log.Column(s.column)
		if !ok {
			continue
		}
		if len(c.Data) != len(t.Data) {
			return nil, fmt.Errorf("column %s has a different row count", c.Name)
		}
		if s.key == "acc_z_mean" {
			s.scale = acc1G(log.Info)
		}
		out = append(out, binColumn(s, c, bins))
	}
	return out, nil
}

// acc1G reads the header's acc_1G, as propose does, falling back to 2048.
func acc1G(info map[string]string) float64 {
	if v, err := strconv.ParseFloat(info["acc_1g"], 64); err == nil && v > 0 {
		return v
	}
	return 2048
}

func binColumn(s spec, c traces.Column, bins []int) Lane {
	lane := Lane{Key: s.key, Label: s.label, Unit: s.unit, Lo: s.lo, Hi: s.hi, Bad: s.bad, V: make([]*float64, bins[len(bins)-1]+1)}
	sums := make([]float64, len(lane.V))
	counts := make([]int, len(lane.V))
	for i, raw := range c.Data {
		if raw == traces.Missing {
			continue
		}
		v := (float64(raw)/math.Pow10(c.Decimals) - s.offset) / s.scale
		n := bins[i]
		if counts[n] == 0 || s.op == "min" && v < sums[n] || s.op == "max" && v > sums[n] {
			sums[n] = v
		} else if s.op == "mean" {
			sums[n] += v
		}
		counts[n]++
	}
	for i, count := range counts {
		if count == 0 {
			continue
		}
		v := sums[i]
		if s.op == "mean" {
			v /= float64(count)
		}
		lane.V[i] = &v
	}
	return lane
}

func clockBins(times []int64, ticks int64) ([]int, error) {
	bins := make([]int, len(times))
	previous := times[0]
	for i, t := range times {
		// Bound allocations to 2^20 seconds (over twelve days) even for a damaged
		// clock. A negative elapsed value also catches signed subtraction overflow.
		elapsed := t - times[0]
		if t < previous || elapsed < 0 || elapsed/ticks >= 1<<20 {
			return nil, ErrClock
		}
		bins[i] = int(elapsed / ticks)
		previous = t
	}
	return bins, nil
}
