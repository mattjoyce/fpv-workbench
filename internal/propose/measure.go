package propose

import (
	"fmt"
	"math"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/mattjoyce/fpv-workbench/internal/blackbox"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
	"github.com/mattjoyce/fpv-workbench/internal/wire"
)

// series reads a column as floats, the stored integer over ten to its decimals.
// The quotient is exactly rounded, so it is the float Python reads from the same
// text. A cell with no reading is left out, as Python's num() leaves out an
// empty one.
func series(l traces.Log, name string) []float64 {
	c, ok := l.Column(name)
	if !ok {
		return nil
	}
	div := math.Pow10(c.Decimals)
	out := make([]float64, 0, len(c.Data))
	for _, v := range c.Data {
		if v != traces.Missing {
			out = append(out, float64(v)/div)
		}
	}
	return out
}

func extent(xs []float64) (lo, hi float64, ok bool) {
	if len(xs) == 0 {
		return 0, 0, false
	}
	lo, hi = xs[0], xs[0]
	for _, x := range xs {
		lo, hi = min(lo, x), max(hi, x)
	}
	return lo, hi, true
}

// sumOf is Python's round(sum(xs), scale). The sum of nothing is the integer 0,
// and round of an integer is an integer, so no frame at all is written 0 and
// not 0.0, which is a different number to Anam.
func sumOf(xs []float64, scale int) wire.Num {
	if len(xs) == 0 {
		return wire.Int(0)
	}
	return wire.Fixed(wire.Sum(xs), scale)
}

// blackboxFacts is what a decoded blackbox log gives the fact: everything but
// the identity, the file and the time, which come from the placement.
func blackboxFacts(lg traces.Log, p *Blackbox, decoderLabel string) error {
	tc, ok := lg.Column("time_us")
	if !ok || len(tc.Data) < 2 {
		return fmt.Errorf("the log has no usable time column (%d rows)", lg.Rows)
	}
	t := tc.Data
	dur := float64(t[len(t)-1]-t[0]) / 1e6
	p.DurationS = wire.Fixed(dur, 1)
	p.Frames = wire.Int(int64(len(t)))
	if dur > 0 {
		p.LogRateHz = wire.Fixed(float64(len(t))/dur, 0)
	}
	if v, ok := lg.Info["clean_end"]; ok {
		clean := v == "true"
		p.Complete = &clean
	}
	p.CraftName = lg.Info["craft_name"]
	fw := Firmware{Revision: lg.Info["firmware_revision"], Date: lg.Info["firmware_date"], Board: lg.Info["board"]}
	if _, version, ok := strings.Cut(lg.Info["firmware"], " "); ok {
		fw.Version = version
	}
	if fw != (Firmware{}) {
		p.Firmware = &fw
	}
	// The decoder's version is its label, "blackbox-tools <short revision>", which
	// is the same on every machine and after every rebuild. The build stamp the
	// cache key carries is not in the fact: it would supersede every log whenever
	// another machine ran propose. With no label the field is left out.
	p.Decoder = &Decoder{Tool: "blackbox_decode", Version: decoderLabel, Args: strings.Join(blackbox.Args[:len(blackbox.Args)-1], " ")}

	// dts is the time to the next frame, and 0 at the last, as anam_measure.py has it.
	dts := make([]float64, len(t))
	for i := 0; i+1 < len(t); i++ {
		dts[i] = float64(t[i+1]-t[i]) / 1e6
	}
	p.Battery = battery(lg, t, dts)
	if n, ok := cellCount(lg); ok {
		if p.Battery == nil {
			p.Battery = &BoxBattery{}
		}
		p.Battery.Cells = wire.Int(n)
	}
	if thr := series(lg, "rc_throttle"); len(thr) > 0 {
		pct := make([]float64, len(thr))
		for i, v := range thr {
			pct[i] = (v - 1000) / 10
		}
		_, hi, _ := extent(pct)
		p.Control = &BoxControl{ThrottleMeanPct: wire.Fixed(wire.Mean(pct), 1), ThrottleMaxPct: wire.Fixed(hi, 1)}
	}
	p.Motion = motion(lg)
	if rx, ok := lg.Column("rx_signal"); ok && len(rx.Data) == len(t) {
		var lost []float64
		for i, v := range rx.Data {
			if v == 0 {
				lost = append(lost, dts[i])
			}
		}
		p.Link = &BoxLink{FailsafeS: sumOf(lost, 2)}
	}
	p.FlightModes = armedModes(lg)
	return nil
}

// cellCandidates are the cell counts, from one to eight, that put the pack's
// voltage when the log began between the least and the greatest cell voltage of
// the log's header: each cell then sits within the range the pack is configured
// for. The header's values are in hundredths of a volt. have says the header gave
// both, and it is false for a log the cache holds from before the decode job kept
// them.
func cellCandidates(lg traces.Log) (counts []int64, have bool) {
	ref, err := strconv.Atoi(lg.Info["vbat_ref"])
	parts := strings.Split(lg.Info["vbat_cell_voltage"], ",")
	if err != nil || ref <= 0 || len(parts) != 3 {
		return nil, false
	}
	least, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
	most, err2 := strconv.Atoi(strings.TrimSpace(parts[2]))
	if err1 != nil || err2 != nil || least <= 0 || most < least {
		return nil, false
	}
	for n := 1; n <= 8; n++ {
		if least*n <= ref && ref <= most*n {
			counts = append(counts, int64(n))
		}
	}
	return counts, true
}

// cellCount is the number of cells when the header says it exactly: one count and
// no other puts the starting voltage between the cell limits. A pack at a voltage
// two counts would both explain, or none would, has no count stated.
func cellCount(lg traces.Log) (int64, bool) {
	if counts, have := cellCandidates(lg); have && len(counts) == 1 {
		return counts[0], true
	}
	return 0, false
}

// battery is the pack as the log saw it, or nil when the log has no voltage or
// current for every frame.
func battery(lg traces.Log, t []int64, dts []float64) *BoxBattery {
	vbat, cur := series(lg, "vbat"), series(lg, "current")
	if len(vbat) != len(t) || len(cur) != len(t) {
		return nil
	}
	var below, prods []float64
	for i := range t {
		if vbat[i] < 3.3 {
			below = append(below, dts[i])
		}
		// The product is rounded before it is summed, so that arm64 does not
		// fuse the multiply and the add (review 3.3 B1).
		prods = append(prods, float64(cur[i]*dts[i]))
	}
	lo, _, _ := extent(vbat)
	_, curMax, _ := extent(cur)
	b := BoxBattery{
		VbatStartV: wire.Fixed(vbat[0], 2), VbatEndV: wire.Fixed(vbat[len(vbat)-1], 2), VbatMinV: wire.Fixed(lo, 2),
		SecondsBelow33: sumOf(below, 1),
		CurrentMeanA:   wire.Fixed(wire.Mean(cur), 2), CurrentMaxA: wire.Fixed(curMax, 2),
		MahIntegrated: wire.Fixed(wire.Sum(prods)/3.6, 0),
	}
	if e := series(lg, "energy"); len(e) > 0 {
		b.MahFC = wire.Fixed(e[len(e)-1], 0)
	}
	return &b
}

// motion is the largest gyro reading and the largest acceleration, in g.
func motion(lg traces.Log) *BoxMotion {
	var m BoxMotion
	gyro := [3][]float64{series(lg, "gyro_roll"), series(lg, "gyro_pitch"), series(lg, "gyro_yaw")}
	if len(gyro[0]) > 0 && len(gyro[1]) == len(gyro[0]) && len(gyro[2]) == len(gyro[0]) {
		peak := 0.0
		for i := range gyro[0] {
			for a := range gyro {
				peak = max(peak, math.Abs(gyro[a][i]))
			}
		}
		m.GyroMaxDps = wire.Fixed(peak, 0)
	}
	acc := [3][]float64{series(lg, "acc_x"), series(lg, "acc_y"), series(lg, "acc_z")}
	if len(acc[0]) > 0 && len(acc[1]) == len(acc[0]) && len(acc[2]) == len(acc[0]) {
		one := 2048.0
		if v, err := strconv.ParseFloat(lg.Info["acc_1g"], 64); err == nil && v > 0 {
			one = v
		}
		peak := 0.0
		for i := range acc[0] {
			x, y, z := acc[0][i], acc[1][i], acc[2][i]
			peak = max(peak, math.Sqrt(wire.Sum([]float64{float64(x * x), float64(y * y), float64(z * z)})))
		}
		m.AccelPeakG = wire.Fixed(peak/one, 1)
	}
	if m == (BoxMotion{}) {
		return nil
	}
	return &m
}

// armedModes lists the modes the log was armed in, in the order angle, horizon,
// acro. The traces have already named them with the firmware's table.
func armedModes(lg traces.Log) []string {
	var out []string
	for part := range strings.SplitSeq(lg.Info["flight_modes"], ",") {
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

// radioSensors are the sensors a radio log fact lists, in the header's order, as
// anam_measure.py listed them.
var radioSensors = []string{"1RSS", "2RSS", "RQly", "RSNR", "ANT", "RFMD", "TPWR", "TRSS", "TQly", "TSNR", "Ptch", "Roll", "Yaw", "RxBt", "Curr", "Capa", "Bat%", "FM"}

// radioFacts is what a radio log gives the fact, apart from its identity, file,
// zone and notes.
func radioFacts(lg traces.Log, p *Radio) error {
	tc, ok := lg.Column("time_ms")
	if !ok || len(tc.Data) == 0 {
		return fmt.Errorf("the radio log has no rows")
	}
	t := tc.Data
	p.Rows = wire.Int(int64(len(t)))
	p.DurationS = wire.Fixed(float64(t[len(t)-1]-t[0])/1000, 1)
	if len(t) > 1 {
		gaps := make([]float64, len(t)-1)
		for i := range gaps {
			gaps[i] = float64((t[i+1]-t[i])*1000) / 1e6
		}
		slices.Sort(gaps)
		median := gaps[len(gaps)/2]
		if len(gaps)%2 == 0 {
			median = (gaps[len(gaps)/2-1] + gaps[len(gaps)/2]) / 2
		}
		p.IntervalS = wire.Fixed(median, 3)
	}
	for _, name := range strings.Split(lg.Info["sensors"], ",") {
		if slices.Contains(radioSensors, name) {
			p.Sensors = append(p.Sensors, name)
		}
	}
	p.Link, p.Battery = radioLink(lg), radioBattery(lg)
	if fm, ok := lg.Column("fm"); ok {
		for _, s := range fm.Strings {
			if s != "" {
				p.FlightModes = append(p.FlightModes, s)
			}
		}
		slices.Sort(p.FlightModes)
	}
	return nil
}

func lo(xs []float64) wire.Num { v, _, ok := extent(xs); return exactIf(v, ok) }
func hi(xs []float64) wire.Num { _, v, ok := extent(xs); return exactIf(v, ok) }

func mean1(xs []float64) wire.Num {
	if len(xs) == 0 {
		return wire.Num{}
	}
	return wire.Fixed(wire.Mean(xs), 1)
}

// radioLink summarises the link sensors, as anam_measure.py did: the least and
// the mean of what the radio heard, and the largest power it sent at.
func radioLink(lg traces.Log) *RadioLink {
	rss, rq := series(lg, "rss1"), series(lg, "rqly")
	link := RadioLink{
		RSSI1MinDbm: lo(rss), RSSI1MeanDbm: mean1(rss), LinkQualityMinPct: lo(rq), LinkQualityMeanPct: mean1(rq),
		SNRMinDB: lo(series(lg, "rsnr")), TxPowerMaxMw: hi(series(lg, "tpwr")),
		DownlinkRSSIMinDbm: lo(series(lg, "trss")), DownlinkQualityMinP: lo(series(lg, "tqly")),
	}
	if link == (RadioLink{}) {
		return nil
	}
	return &link
}

// radioBattery summarises the receiver's battery: where it began and ended, its
// least and the current and capacity it reached.
func radioBattery(lg traces.Log) *RadioBattery {
	rxbt := series(lg, "rxbt")
	var start, end wire.Num
	if len(rxbt) > 0 {
		start, end = wire.Exact(rxbt[0]), wire.Exact(rxbt[len(rxbt)-1])
	}
	var tx wire.Num
	if v := series(lg, "txbat"); len(v) > 0 {
		tx = wire.Exact(v[0])
	}
	bat := RadioBattery{RxBattStartV: start, RxBattMinV: lo(rxbt), RxBattEndV: end, CurrentMaxA: hi(series(lg, "curr")), CapacityMah: hi(series(lg, "capa")), TxBattV: tx}
	if bat == (RadioBattery{}) {
		return nil
	}
	return &bat
}

func exactIf(x float64, ok bool) wire.Num {
	if !ok {
		return wire.Num{}
	}
	return wire.Exact(x)
}

// modelOf is the radio model, the first part of a radio log's file name.
func modelOf(file string) string {
	m, _, _ := strings.Cut(path.Base(file), "-")
	return m
}

// idPrefix is the first twelve hex digits of a sha256, which every id on Anam
// is built from.
func idPrefix(sha string) string { return sha[:12] }

// shaPrefix is idPrefix for a digest that may be absent or short, as an evidence
// file outside the manifests is, and is empty then.
func shaPrefix(sha string) string {
	if len(sha) < 12 {
		return ""
	}
	return sha[:12]
}

// idSHA is the digest prefix an id on Anam is built from: the twelve digits that
// follow the type and a colon, as in "bblog:48f9da638566/1" or "txlog:50970f2cd972".
func idSHA(id string) string {
	_, rest, ok := strings.Cut(id, ":")
	if !ok || len(rest) < 12 {
		return ""
	}
	return rest[:12]
}
