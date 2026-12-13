package align

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

// The ways a blackbox log is placed on the radio clock, best evidence first.
const (
	// MethodThrottle fits the radio's throttle to the blackbox's rcCommand.
	MethodThrottle = "throttle-fit"
	// MethodPackPowerOn places a log whose throttle is held still by the power-on
	// of its pack: the blackbox clock counts from the FC's power-on, and every
	// log of a pack shares it.
	MethodPackPowerOn = "pack-power-on"
	// MethodSticks fits the sticks that move, for a log whose throttle is held
	// still and whose pack has no power-on from a throttle fit.
	MethodSticks = "sticks-fit"
	// MethodFirstRow takes the blackbox's first frame to be the radio's first
	// row. It is a last resort and has low confidence.
	MethodFirstRow = "first-row"
)

// Confidence levels. They are about the placement, and the rules are in
// ARCHITECTURE.md under "Contracts".
const (
	High   = "high"
	Medium = "medium"
	Low    = "low"
)

// Thresholds. 12-12's throttle fits all correlate above 0.99 and its stick fits
// above 0.99, so these leave room.
const (
	// minThrottleCorr is the weakest throttle fit taken as placing a log.
	minThrottleCorr = 0.95
	// minStickCorr is the weakest stick fit taken as placing a log.
	minStickCorr = 0.98
	// minPeakMargin is how far a fit's score must stand above the best other
	// peak more than 100 ms away for the fit to place a log. The true fits of
	// 12-12 stand at least 0.26 above theirs, so this leaves room.
	minPeakMargin = 0.05
	// packWindow is how far two logs' power-ons may differ and still be one pack.
	// A pack change is minutes, and the FC clock drifts by milliseconds.
	packWindowMs = 2000
	// crossCheckMs is how far a stick fit may sit from its pack's power-on before
	// the two are said to disagree.
	crossCheckMs = 50
	// durationSlack bounds how far a radio log's length may differ from its
	// blackbox log's for the two to be a pair: seconds plus a fraction of the length.
	durationSlackS    = 5.0
	durationSlackFrac = 0.05
)

// radio is one radio log as align reads it.
type radio struct {
	file, sha string
	log       traces.Log
	armed     bool
	startMs   int64
	duration  float64 // seconds
}

// box is one log of one blackbox file.
type box struct {
	file, sha string
	index     int
	digest    string // of the decoded content
	log       traces.Log
	single    bool // its file holds only this log
	duration  float64
	// gyro is the log's turning, for placing a clip, and gyroErr why there is none.
	gyro    gyro
	gyroErr error
	// armGapMs is how long before the log's first frame the flight controller armed,
	// from the log's sync beep, or nil when the log has none that is a sane distance
	// before it.
	armGapMs *int64
}

type boxKey struct {
	file string
	log  int
}

func (b *box) key() boxKey { return boxKey{b.file, b.index} }

// Duplicate says a log is another log's content again, as the whole-flash dump
// of a blackbox repeats each log of the individual files.
type Duplicate struct {
	Log         int    `json:"log"`
	Of          string `json:"of"`
	OfLog       int    `json:"of_log"`
	ContentHash string `json:"content_sha256"`
}

// Unplaced says why a log has no placement.
type Unplaced struct {
	Log    int    `json:"log"`
	Reason string `json:"reason"`
}

// input is everything the placement reads.
type input struct {
	radios []*radio
	boxes  []*box
	// offset is the radio's zone as "+11:00", empty when unknown.
	offset string
	// names are the battery names and order the one-based index into them of each
	// pack in time order. Both are empty without a pack order from a session file.
	names []string
	order []int
}

// named says whether the session file's pack order fits the packs measured.
func (in input) named(measured int) bool { return len(in.order) > 0 && len(in.order) == measured }

type outcome struct {
	placements map[boxKey]Placement
	unplaced   map[boxKey]string
	dups       map[boxKey]Duplicate
	radios     []RadioLog
	packs      Packs
}

// RadioLog says what became of a radio log.
type RadioLog struct {
	File string `json:"file"`
	// Status is "paired", "never armed" or "no blackbox log".
	Status string `json:"status"`
	// PairedWith is the blackbox file and log, for a paired one.
	PairedWith string `json:"paired_with,omitempty"`
	PairedLog  int    `json:"paired_log,omitempty"`
}

func clock(ms int64, offset string) string {
	return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000") + offset
}

// dedupe drops every log whose content is another's. A log in a file of its own
// is the original, and a log in a file of several that repeats one is the copy.
// Between two files of one log each, the first by path is kept.
func dedupe(boxes []*box) (kept []*box, dups map[boxKey]Duplicate) {
	dups = map[boxKey]Duplicate{}
	original := map[string]*box{}
	for _, b := range boxes {
		if _, seen := original[b.digest]; !seen && b.single {
			original[b.digest] = b
		}
	}
	for _, b := range boxes {
		o, seen := original[b.digest]
		switch {
		case !seen:
			original[b.digest] = b // the first of a content that has no single-log file
		case o == b:
		default:
			dups[b.key()] = Duplicate{Log: b.index, Of: o.file, OfLog: o.index, ContentHash: b.digest}
			continue
		}
		kept = append(kept, b)
	}
	return kept, dups
}

// flashOrder puts the kept logs in the order they were written to the flash,
// which is the order the pairing walks. Two things say that order. Files of one
// log are in it by name, with the runs of digits compared as numbers, so
// btfl_1000 comes after btfl_101. A file of several logs, such as a whole-flash
// dump, holds its logs in it, and that holds for the logs it repeats too: its
// log i comes before its log i+1, each standing for the kept log it is or
// repeats. Those are the edges of a graph over the kept logs, and the order is
// a topological one that takes, of the logs free to go next, the first by name.
// So a log found only in a dump, or only in an earlier partial dump that a later
// full dump repeats, pairs in its real place and not after every single-log
// file. Dumps that disagree make a cycle, which is broken at the first log by
// name, so the order is always total.
func flashOrder(kept, all []*box, dups map[boxKey]Duplicate) []*box {
	byName := func(a, b *box) int {
		return cmp.Or(naturalCompare(a.file, b.file), cmp.Compare(a.index, b.index))
	}
	order := slices.Clone(kept)
	slices.SortStableFunc(order, byName)
	keptAt := map[boxKey]*box{}
	for _, b := range kept {
		keptAt[b.key()] = b
	}
	// rep is the kept log a log is or repeats, nil for one dropped as unusable.
	rep := func(b *box) *box {
		if d, ok := dups[b.key()]; ok {
			return keptAt[boxKey{d.Of, d.OfLog}]
		}
		return keptAt[b.key()]
	}
	g := &flashGraph{next: map[*box]map[*box]bool{}, before: map[*box]int{}}
	var prev *box
	for _, b := range order {
		if b.single {
			g.edge(prev, b)
			prev = b
		}
	}
	files := map[string][]*box{}
	for _, b := range all {
		if !b.single {
			files[b.file] = append(files[b.file], b)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		logs := files[name]
		slices.SortFunc(logs, byName)
		prev = nil
		for _, b := range logs {
			if r := rep(b); r != nil {
				g.edge(prev, r)
				prev = r
			}
		}
	}
	return g.sort(order)
}

// flashGraph says which kept log comes straight before which.
type flashGraph struct {
	next   map[*box]map[*box]bool
	before map[*box]int // how many logs must come before each
}

func (g *flashGraph) edge(x, y *box) {
	if x == nil || y == nil || x == y || g.next[x][y] {
		return
	}
	if g.next[x] == nil {
		g.next[x] = map[*box]bool{}
	}
	g.next[x][y] = true
	g.before[y]++
}

// sort takes, again and again, the first log of byName that nothing left must
// come before, and when a cycle leaves none, the first one on a cycle that
// nothing outside it feeds.
func (g *flashGraph) sort(byName []*box) []*box {
	out := make([]*box, 0, len(byName))
	left := slices.Clone(byName)
	for len(left) > 0 {
		at := slices.IndexFunc(left, func(b *box) bool { return g.before[b] == 0 })
		if at < 0 {
			at = g.cycleStart(left) // the dumps disagree, so the name decides among the cycle's logs
		}
		b := left[at]
		left = slices.Delete(left, at, at+1)
		out = append(out, b)
		for y := range g.next[b] {
			g.before[y]--
		}
	}
	return out
}

// cycleStart is the index in left, which is in name order, of the first log on
// a cycle that no log outside the cycle must come before. Every log of left has
// one that must come before it, so such a cycle exists. A log that only follows
// the cycle, or a cycle that another one feeds, is not a place to break it:
// taking that first would put it before logs the dumps put ahead of it.
func (g *flashGraph) cycleStart(left []*box) int {
	reach := make(map[*box]map[*box]bool, len(left))
	for _, b := range left {
		seen := map[*box]bool{}
		var walk func(x *box)
		walk = func(x *box) {
			for y := range g.next[x] {
				if !seen[y] && slices.Contains(left, y) {
					seen[y] = true
					walk(y)
				}
			}
		}
		walk(b)
		reach[b] = seen
	}
	for at, x := range left {
		inCycle := func(y *box) bool { return y == x || reach[x][y] && reach[y][x] }
		fed := false
		for _, y := range left {
			for _, p := range left {
				fed = fed || inCycle(y) && g.next[p][y] && !inCycle(p)
			}
		}
		if !fed {
			return at
		}
	}
	return 0
}

// naturalCompare compares two file names with each run of digits read as a
// number, so "btfl_99" < "btfl_100" < "btfl_1000". Names equal as numbers, such
// as "a01" and "a1", fall back to their bytes, so the order is total.
func naturalCompare(a, b string) int {
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		if isDigit(a[i]) && isDigit(b[j]) {
			ei, ej := digitsEnd(a, i), digitsEnd(b, j)
			na, nb := strings.TrimLeft(a[i:ei], "0"), strings.TrimLeft(b[j:ej], "0")
			if c := cmp.Or(cmp.Compare(len(na), len(nb)), strings.Compare(na, nb)); c != 0 {
				return c
			}
			i, j = ei, ej
			continue
		}
		if c := cmp.Compare(a[i], b[j]); c != 0 {
			return c
		}
		i, j = i+1, j+1
	}
	return cmp.Or(cmp.Compare(len(a)-i, len(b)-j), strings.Compare(a, b))
}

func isDigit(c byte) bool { return '0' <= c && c <= '9' }

func digitsEnd(s string, i int) int {
	for i < len(s) && isDigit(s[i]) {
		i++
	}
	return i
}

// pairUp pairs armed radio logs with blackbox logs in time order. Both lists run
// forward in time, so a pairing never crosses itself, and a pair must be close in
// length: a radio log runs from the arm and the blackbox from the same arm, and
// they end together to within a few seconds. Among the pairings that match the
// most logs it takes the one with the least length difference. A log with no
// partner is left out and reported.
func pairUp(radios []*radio, boxes []*box) map[int]int {
	n, m := len(radios), len(boxes)
	const skip = 1000.0
	cost := make([][]float64, n+1)
	for i := range cost {
		cost[i] = make([]float64, m+1)
		cost[i][0] = float64(i) * skip
	}
	for j := 1; j <= m; j++ {
		cost[0][j] = float64(j) * skip
	}
	diff := func(i, j int) (float64, bool) {
		d := math.Abs(radios[i].duration - boxes[j].duration)
		return d, d <= durationSlackS+float64(durationSlackFrac*boxes[j].duration)
	}
	for i := 1; i <= n; i++ {
		for j := 1; j <= m; j++ {
			best := min(cost[i-1][j], cost[i][j-1]) + skip
			if d, ok := diff(i-1, j-1); ok {
				best = min(best, cost[i-1][j-1]+d)
			}
			cost[i][j] = best
		}
	}
	pairs := map[int]int{}
	for i, j := n, m; i > 0 && j > 0; {
		if d, ok := diff(i-1, j-1); ok && cost[i][j] == cost[i-1][j-1]+d {
			pairs[i-1] = j - 1
			i, j = i-1, j-1
		} else if cost[i][j] == cost[i-1][j]+skip {
			i--
		} else {
			j--
		}
	}
	return pairs
}

// armed says whether a radio log ever armed: the radio marks the flight mode of
// a disarmed model with a trailing "!".
func armed(l traces.Log) bool {
	fm, ok := l.Column("fm")
	if !ok {
		return false
	}
	for _, s := range fm.Strings {
		if len(s) > 0 && s[len(s)-1] != '!' {
			return true
		}
	}
	return false
}

// arm is one pair as it is worked on.
type arm struct {
	radio *radio
	box   *box
	p     *pair
	// thr is the throttle fit and sticks the stick fit, when they place the log.
	thr, stk     *fit
	thrOK, stkOK bool
	// weak says why a fit did not place the log, when one was tried.
	weak []string
	pack int // index into the packs, -1 for none
}

// startMs is the first frame on the radio clock for a fit.
func (a *arm) startMs(f fit) int64 {
	return a.radio.startMs + int64(math.Round(f.shift*100))*10
}

// t0Ms is the blackbox's first frame, in milliseconds since FC power-on.
func (a *arm) t0Ms() int64 {
	c, _ := a.box.log.Column("time_us")
	return int64(math.Round(float64(c.Data[0]) / 1000))
}

func (a *arm) powerOnMs(f fit) int64 { return a.startMs(f) - a.t0Ms() }

// firstRowPowerOnMs is the power-on if the first frame were the radio's first row.
func (a *arm) firstRowPowerOnMs() int64 { return a.radio.startMs - a.t0Ms() }

type pack struct {
	arms []int // indexes into the arms, in order
	// fitted is the power-ons of the arms a fit placed, throttle ones first.
	throttle, sticks []int64
	// powerOn is the pack's power-on, and from says which fits gave it.
	powerOn int64
	from    string // MethodThrottle, MethodSticks or MethodFirstRow
}

// meanMs is the mean of power-ons, to the millisecond. The scatter of one arm's
// power-on is the 10 ms step of the search and the fit's own noise, which has no
// outliers to guard against, and a bad arm shows in the pack's spread.
func meanMs(v []int64) int64 {
	var s float64
	for _, x := range v {
		s += float64(x)
	}
	return int64(math.Round(s / float64(len(v))))
}

// spreadMs is how far apart the fits that gave the power-on put it.
func (p *pack) spreadMs() int64 {
	v := p.throttle
	if p.from == MethodSticks {
		v = p.sticks
	}
	if len(v) < 2 {
		return 0
	}
	return slices.Max(v) - slices.Min(v)
}

func (p *pack) settle() {
	switch {
	case len(p.throttle) > 0:
		p.powerOn, p.from = meanMs(p.throttle), MethodThrottle
	case len(p.sticks) > 0:
		p.powerOn, p.from = meanMs(p.sticks), MethodSticks
	}
}

// compute places every blackbox log it can.
func compute(in input) outcome {
	out := outcome{placements: map[boxKey]Placement{}, unplaced: map[boxKey]string{}}
	var usable []*box
	for _, b := range in.boxes {
		if b.log.Rows == 0 {
			out.unplaced[b.key()] = "the log has no frames to place"
			continue
		}
		usable = append(usable, b)
	}
	boxes, dups := dedupe(usable)
	out.dups = dups
	var radios []*radio
	for _, r := range in.radios {
		if r.armed {
			radios = append(radios, r)
		}
	}
	slices.SortStableFunc(radios, func(a, b *radio) int { return cmp.Compare(a.startMs, b.startMs) })
	boxes = flashOrder(boxes, usable, dups)
	pairs := pairUp(radios, boxes)

	var arms []*arm
	paired := map[int]bool{}
	for ri, bi := range pairs {
		paired[bi] = true
		a := &arm{radio: radios[ri], box: boxes[bi], pack: -1}
		p, err := newPair(a.radio.log, a.box.log)
		if err != nil {
			out.unplaced[a.box.key()] = "paired with " + a.radio.file + " but cannot be compared: " + err.Error()
			continue
		}
		a.p = p
		arms = append(arms, a)
	}
	slices.SortFunc(arms, func(a, b *arm) int { return cmp.Compare(a.radio.startMs, b.radio.startMs) })
	for bi, b := range boxes {
		if !paired[bi] {
			out.unplaced[b.key()] = "no armed radio log pairs with it (no radio log of about its length at that point in the session)"
		}
	}

	for _, a := range arms {
		a.fits()
	}
	packs := formPacks(arms)
	out.packs = in.describePacks(packs, arms)
	for _, a := range arms {
		out.placements[a.box.key()] = in.place(a, packs)
	}
	out.radios = radioLogs(in.radios, arms)
	return out
}

// fits tries the two fits that can place a log on their own.
func (a *arm) fits() {
	if a.p.moving[throttle] {
		f, ok := a.p.search([]int{throttle})
		switch {
		case ok && f.score >= minThrottleCorr && distinct(f):
			a.thr, a.thrOK = &f, true
		case ok && f.score >= minThrottleCorr:
			a.weak = append(a.weak, notDistinct("the throttle", f))
		case ok:
			a.weak = append(a.weak, fmt.Sprintf("the throttle moved but its best fit correlates at %.2f, under %.2f, so it does not place the log", f.score, minThrottleCorr))
		}
	}
	if a.p.moving[roll] || a.p.moving[pitch] || a.p.moving[yaw] {
		f, ok := a.p.search([]int{roll, pitch, yaw})
		switch {
		case ok && f.score >= minStickCorr && distinct(f):
			a.stk, a.stkOK = &f, true
		case ok && f.score >= minStickCorr:
			a.weak = append(a.weak, notDistinct("the sticks that moved", f))
		case ok:
			a.weak = append(a.weak, fmt.Sprintf("the sticks that moved fit at %.2f, under %.2f, so they do not place the log", f.score, minStickCorr))
		}
	}
}

// distinct says whether a fit stands out from every other peak of the search
// more than 100 ms away, so the data says which shift it is and not only that
// some shift fits. A log of one punch, with a like punch in the radio log
// before it, fits at both, and the better of the two can be the wrong one.
func distinct(f fit) bool { return f.score-f.runnerUp >= minPeakMargin }

func notDistinct(what string, f fit) string {
	return fmt.Sprintf("%s fits at %.3f, but another shift more than %d ms away fits at %.3f, within %.2f of it, so the fit does not say which shift is right and does not place the log",
		what, f.score, peakSeparation*searchStepMs, f.runnerUp, minPeakMargin)
}

// formPacks groups the arms by FC power-on. An arm that a fit placed has a
// power-on of its own, and the arms of one pack agree on it to within
// milliseconds. An arm with no fit joins the pack its first-row power-on is
// within two seconds of, and otherwise stands alone. Packs are numbered in time.
func formPacks(arms []*arm) []*pack {
	var packs []*pack
	for _, a := range arms {
		var at int64
		switch {
		case a.thrOK:
			at = a.powerOnMs(*a.thr)
		case a.stkOK:
			at = a.powerOnMs(*a.stk)
		default:
			continue
		}
		// Packs are in time, so only the latest can take an arm.
		if n := len(packs); n == 0 || abs(at-packs[n-1].powerOn) > packWindowMs {
			packs = append(packs, &pack{powerOn: at})
		}
		last := packs[len(packs)-1]
		a.pack = len(packs) - 1
		last.arms = append(last.arms, slices.Index(arms, a))
		if a.thrOK {
			last.throttle = append(last.throttle, at)
		} else {
			last.sticks = append(last.sticks, at)
		}
		last.settle()
	}
	for _, a := range arms {
		if !a.thrOK && !a.stkOK {
			packs = joinWithoutFit(packs, arms, a)
		}
	}
	return numberPacks(packs, arms)
}

// joinWithoutFit puts an arm that no fit placed in the pack its first-row
// power-on is within two seconds of, as the legacy matcher did, preferring a pack
// that fits made. Otherwise it joins a pack of first rows, or starts one.
func joinWithoutFit(packs []*pack, arms []*arm, a *arm) []*pack {
	at := a.firstRowPowerOnMs()
	best, gap := -1, int64(packWindowMs)
	for _, fromFit := range []bool{true, false} {
		for i, p := range packs {
			if (p.from == MethodFirstRow) == fromFit {
				continue
			}
			if g := abs(at - p.powerOn); g <= gap {
				best, gap = i, g
			}
		}
		if best >= 0 {
			break
		}
	}
	if best < 0 {
		packs = append(packs, &pack{powerOn: at, from: MethodFirstRow})
		best = len(packs) - 1
	}
	a.pack = best
	packs[best].arms = append(packs[best].arms, slices.Index(arms, a))
	return packs
}

// numberPacks sorts the packs by power-on, so that pack 1 is the first one the
// FC was powered for, and renumbers the arms to match.
func numberPacks(packs []*pack, arms []*arm) []*pack {
	order := make([]int, len(packs))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(x, y int) int { return cmp.Compare(packs[x].powerOn, packs[y].powerOn) })
	rank := make([]int, len(packs))
	sorted := make([]*pack, len(packs))
	for n, i := range order {
		rank[i], sorted[n] = n, packs[i]
	}
	for _, a := range arms {
		a.pack = rank[a.pack]
	}
	return sorted
}

func abs(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

// place decides how one arm is placed, and builds its placement.
func (in input) place(a *arm, packs []*pack) Placement {
	pk := packs[a.pack]
	pl := Placement{Schema: PlacementSchema, Kind: "blackbox", File: a.box.file, SHA256: a.box.sha, Log: a.box.index,
		RadioFile: a.radio.file, Pack: a.pack + 1, Notes: []string{}}
	pl.Notes = append(pl.Notes, a.weak...)
	var shiftFit fit
	var axesFitted []int
	var gap int64 // from the stick fit to the pack's power-on, when both are known
	switch {
	case a.thrOK:
		pl.Method, shiftFit, axesFitted = MethodThrottle, *a.thr, []int{throttle}
		pl.StartMs = a.startMs(shiftFit)
	case pk.from == MethodThrottle || (pk.from == MethodSticks && !a.stkOK):
		pl.Method = MethodPackPowerOn
		pl.StartMs = pk.powerOn + a.t0Ms()
		shiftFit = fit{shift: float64(pl.StartMs-a.radio.startMs) / 1000}
		if a.stkOK {
			if gap = abs(a.startMs(*a.stk) - pl.StartMs); gap > crossCheckMs {
				// A sound stick fit that the pack's clock does not explain is the
				// better evidence, and the disagreement is worth saying.
				pl.Method, shiftFit, axesFitted = MethodSticks, *a.stk, movingSticks(a.p)
				pl.StartMs = a.startMs(shiftFit)
				pl.Notes = append(pl.Notes, fmt.Sprintf("the stick fit is %d ms from the pack's power-on, so the pack's clock does not explain this log; the fit is used, and the log stays in pack %d, since the power-on this fit gives is within %d ms of the pack's", gap, a.pack+1, packWindowMs))
			} else {
				pl.Notes = append(pl.Notes, fmt.Sprintf("the stick fit agrees with the pack's power-on to %d ms", gap))
			}
		}
	case a.stkOK:
		pl.Method, shiftFit, axesFitted = MethodSticks, *a.stk, movingSticks(a.p)
		pl.StartMs = a.startMs(shiftFit)
	default:
		pl.Method = MethodFirstRow
		pl.StartMs = a.radio.startMs
		pl.Notes = append(pl.Notes, "nothing to fit and no pack power-on, so the first frame is taken as the radio log's first row")
	}
	pl.PowerOnMs = pl.StartMs - a.t0Ms()
	pl.OffsetMs = pl.StartMs - a.radio.startMs
	pl.UncertaintyMs = uncertainty(pl.Method, pk, gap)
	pl.Start = clock(pl.StartMs, in.offset)
	pl.PowerOn = clock(pl.PowerOnMs, in.offset)
	pl.CrossChecks = a.p.check(shiftFit)
	if len(axesFitted) == 0 && pl.Method == MethodPackPowerOn {
		axesFitted = movingSticks(a.p)
	}
	corr, rms := fitStats(pl.CrossChecks, axesFitted)
	pl.Correlation = corr
	if pl.Method == MethodThrottle {
		pl.ResidualUs = rms
	} else {
		pl.SticksResidualUs = rms
	}
	pl.Confidence = confidence(pl, pk, a)
	if in.named(len(packs)) {
		pl.Battery = in.names[in.order[a.pack]-1]
	}
	return pl
}

func movingSticks(p *pair) []int {
	var s []int
	for _, a := range []int{roll, pitch, yaw} {
		if p.moving[a] {
			s = append(s, a)
		}
	}
	return s
}

// fitStats reads the evidence for a placement off its cross-checks: the
// correlation of the throttle for a throttle fit, the mean over the moving
// sticks otherwise, and the RMS difference over the same sticks. It works on the
// unrounded values, so the placement keeps full precision.
func fitStats(checks []Agreement, on []int) (corr, rms *float64) {
	var cs, rs []float64
	for _, a := range on {
		c := checks[a] // the checks are in the order of the axes
		if c.Corr != nil {
			cs = append(cs, c.corr)
		}
		rs = append(rs, c.meanSq)
	}
	if len(cs) > 0 {
		v := mean(cs) + 0 // + 0 turns a negative zero, which JSON writes as "-0", into zero
		corr = &v
	}
	if len(rs) > 0 {
		v := math.Sqrt(mean(rs))
		rms = &v
	}
	return corr, rms
}

// searchStepMs is the step of the search, which bounds every fitted placement.
const searchStepMs = 10

// uncertainty bounds a placement's start, in milliseconds rounded up. A fit is
// good to the search step. A pack's power-on is good to the spread of the fits
// that gave it, plus the step of those fits, plus how far this log's own stick
// fit is from it when there is one. A first row is unknown.
func uncertainty(method string, pk *pack, gap int64) *int64 {
	var u int64
	switch method {
	case MethodThrottle, MethodSticks:
		u = searchStepMs
	case MethodPackPowerOn:
		u = pk.spreadMs() + searchStepMs + gap
	default:
		return nil
	}
	return &u
}

// round rounds to a number of decimal places. It never returns a negative zero,
// which JSON would write as "-0".
func round(v float64, places int) float64 {
	p := math.Pow10(places)
	if r := math.Round(v*p) / p; r != 0 {
		return r
	}
	return 0
}

// confidence says how far a placement can be trusted.
//
// A throttle fit is high when the throttle correlates at 0.99 or better and every
// stick that moved agrees at 0.9 or better, and medium when the throttle
// correlates at 0.95 or better. A stick fit is medium. A pack's power-on is high
// when its pack has two or more throttle fits that agree to 50 ms and at least
// one stick moved and every one that did agrees at 0.98 or better at that
// placement, low when a stick that moved does not agree at 0.9, and medium
// otherwise, which includes a log in which nothing moved. A first row is low.
func confidence(pl Placement, pk *pack, a *arm) string {
	// The correlations are compared before rounding. A stick the radio moved
	// that the blackbox shows still has no correlation at all, which says the
	// two logs disagree on it, so it rules out high.
	worst, compared, undefined := 1.0, 0, false
	for _, c := range pl.CrossChecks {
		if c.Axis == axisNames[throttle] || !c.Moves {
			continue
		}
		if math.IsNaN(c.corr) {
			undefined = true
			continue
		}
		worst = min(worst, c.corr)
		compared++
	}
	switch pl.Method {
	case MethodThrottle:
		if a.thr.score >= 0.99 && worst >= 0.9 && !undefined {
			return High
		}
		return Medium
	case MethodPackPowerOn:
		spread := int64(0)
		if len(pk.throttle) > 0 {
			spread = slices.Max(pk.throttle) - slices.Min(pk.throttle)
		}
		switch {
		case worst < 0.9:
			return Low
		case compared > 0 && !undefined && len(pk.throttle) >= 2 && spread <= crossCheckMs && worst >= 0.98:
			return High
		}
		return Medium
	case MethodSticks:
		return Medium
	}
	return Low
}

func radioLogs(all []*radio, arms []*arm) []RadioLog {
	byRadio := map[*radio]*arm{}
	for _, a := range arms {
		byRadio[a.radio] = a
	}
	out := make([]RadioLog, 0, len(all))
	for _, r := range all {
		rl := RadioLog{File: r.file}
		switch a := byRadio[r]; {
		case a != nil:
			rl.Status, rl.PairedWith, rl.PairedLog = "paired", a.box.file, a.box.index
		case !r.armed:
			rl.Status = "never armed"
		default:
			rl.Status = "no blackbox log"
		}
		out = append(out, rl)
	}
	return out
}

// Pack is one battery's run: the logs between one FC power-on and the next.
type Pack struct {
	Number int `json:"pack"`
	// Battery is the name the session file gives it, for a pack that is proposed.
	Battery string `json:"battery,omitempty"`
	// Proposed is false when the session file and the logs disagree on the packs.
	Proposed  bool   `json:"proposed"`
	PowerOn   string `json:"power_on"`
	PowerOnMs int64  `json:"power_on_ms"`
	// PowerOnFrom is the method of the fits that gave the power-on.
	PowerOnFrom string `json:"power_on_from"`
	// SpreadMs is how far apart the fitted arms put the power-on.
	SpreadMs int64    `json:"power_on_spread_ms"`
	Arms     []ArmRef `json:"arms"`
}

// ArmRef names one arm by its blackbox log.
type ArmRef struct {
	File string `json:"file"`
	Log  int    `json:"log"`
}

// Packs is the packs found, and what the session file says about them.
type Packs struct {
	// Status is "unnamed" without a pack order in a session file, "named" when
	// the order fits the packs measured, and "disagree" when it does not.
	Status string `json:"status"`
	// Measured is the number of packs the logs show, and Declared the number the
	// session file lists, null without one.
	Measured int    `json:"measured"`
	Declared *int   `json:"declared"`
	Reason   string `json:"reason,omitempty"`
	List     []Pack `json:"list"`
}

func (in input) describePacks(packs []*pack, arms []*arm) Packs {
	out := Packs{Status: "unnamed", Measured: len(packs), List: []Pack{}}
	proposed := true
	switch {
	case len(in.order) == 0:
		out.Reason = "the session has no pack order, so the packs are numbered and not named"
	case len(in.order) == len(packs):
		out.Status = "named"
	default:
		out.Status, proposed = "disagree", false
		n := len(in.order)
		out.Declared = &n
		out.Reason = fmt.Sprintf("the session file lists %d packs and the logs show %d; no packs are proposed until the session file is corrected", n, len(packs))
	}
	if len(in.order) > 0 {
		n := len(in.order)
		out.Declared = &n
	}
	for i, p := range packs {
		pk := Pack{Number: i + 1, Proposed: proposed, PowerOnMs: p.powerOn, PowerOnFrom: p.from, Arms: []ArmRef{}}
		pk.PowerOn = clock(p.powerOn, in.offset)
		if proposed && out.Status == "named" {
			pk.Battery = in.names[in.order[i]-1]
		}
		pk.SpreadMs = p.spreadMs()
		for _, ai := range p.arms {
			pk.Arms = append(pk.Arms, ArmRef{File: arms[ai].box.file, Log: arms[ai].box.index})
		}
		out.List = append(out.List, pk)
	}
	return out
}
