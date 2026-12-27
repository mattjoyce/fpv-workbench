package align

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

func place(t *testing.T, o outcome, in input, i int) Placement {
	t.Helper()
	pl, ok := o.placements[in.boxes[i].key()]
	if !ok {
		t.Fatalf("log %d not placed: %q", i, o.unplaced[in.boxes[i].key()])
	}
	return pl
}

func near(t *testing.T, what string, got, want int64, tol int64) {
	t.Helper()
	if d := got - want; d < -tol || d > tol {
		t.Errorf("%s: %d, want %d within %d ms (off by %d)", what, got, want, tol, d)
	}
}

func TestThrottleFitFindsTheFirstFrame(t *testing.T) {
	t.Parallel()
	in, truth := world([]flight{moving(1), moving(2), moving(3)}, 30, []int{3})
	o := compute(in)
	for i := range truth {
		pl := place(t, o, in, i)
		near(t, pl.File, pl.StartMs, truth[i], 10)
		if pl.Method != MethodThrottle || pl.Confidence != High || pl.Pack != 1 || pl.RadioFile != in.radios[i].file {
			t.Errorf("%+v", pl)
		}
		if pl.Correlation == nil || *pl.Correlation < 0.99 || pl.ResidualUs == nil || *pl.ResidualUs > 5 {
			t.Errorf("evidence %v %v", pl.Correlation, pl.ResidualUs)
		}
		if len(pl.CrossChecks) != 4 || pl.CrossChecks[2].Axis != "yaw" || pl.CrossChecks[2].Corr == nil || *pl.CrossChecks[2].Corr < 0.99 {
			t.Errorf("cross-checks %+v", pl.CrossChecks)
		}
		if pl.Schema != PlacementSchema || pl.Kind != "blackbox" || pl.Start == "" || pl.PowerOn == "" {
			t.Errorf("%+v", pl)
		}
	}
	// The three flights share one power-on, which is the pack's.
	if len(o.packs.List) != 1 || o.packs.Status != "unnamed" || len(o.packs.List[0].Arms) != 3 {
		t.Fatalf("%+v", o.packs)
	}
	near(t, "pack power-on", o.packs.List[0].PowerOnMs, truth[0]-80_040, 10)
}

func TestTheShiftIsFoundAnywhereInThreeSeconds(t *testing.T) {
	t.Parallel()
	for _, shift := range []float64{-2.5, -0.37, 0, 1.23, 2.9} {
		f := moving(4)
		rl := synthRadio(f, 1_797_000_000_000, 40, true)
		// The blackbox's first frame is shift seconds after the radio's first
		// row, and a flight that began earlier is cut to what both recorded.
		bl := synthBox(f, 1, shift, 100, 38)
		in := input{radios: []*radio{radioOf("r.csv", rl)}, boxes: []*box{boxOf("b.bbl", true, bl)}}
		o := compute(in)
		pl := place(t, o, in, 0)
		near(t, "start", pl.StartMs, 1_797_000_000_000+int64(shift*1000), 10)
	}
}

func TestAThrottleHeldStillIsPlacedByItsPacksPowerOn(t *testing.T) {
	t.Parallel()
	in, truth := world([]flight{moving(1), turtle(2), moving(3)}, 12, []int{3})
	o := compute(in)
	pl := place(t, o, in, 1)
	near(t, "turtle", pl.StartMs, truth[1], 10)
	if pl.Method != MethodPackPowerOn || pl.Pack != 1 {
		t.Fatalf("%+v", pl)
	}
	if !slices.ContainsFunc(pl.Notes, func(n string) bool { return strings.Contains(n, "stick fit agrees with the pack's power-on") }) {
		t.Errorf("notes %v", pl.Notes)
	}
	if pl.Correlation == nil || *pl.Correlation < 0.99 {
		t.Errorf("the sticks do not agree at the placement: %v", pl.Correlation)
	}
	// A stick that did not move has no correlation or gain to show.
	if th := pl.CrossChecks[3]; th.Axis != "throttle" || th.Moves || th.Corr != nil || th.Gain != nil {
		t.Errorf("%+v", th)
	}
	if o.packs.List[0].PowerOnFrom != MethodThrottle || len(o.packs.List[0].Arms) != 3 {
		t.Errorf("%+v", o.packs.List[0])
	}
}

func TestAStickFitPlacesAFlatThrottleWithNoPackToGoOn(t *testing.T) {
	t.Parallel()
	in, truth := world([]flight{turtle(5)}, 12, []int{1})
	o := compute(in)
	pl := place(t, o, in, 0)
	if pl.Method != MethodSticks || pl.Confidence != Medium {
		t.Fatalf("%+v", pl)
	}
	near(t, "start", pl.StartMs, truth[0], 10)
	if o.packs.List[0].PowerOnFrom != MethodSticks {
		t.Errorf("%+v", o.packs.List[0])
	}
}

func TestNothingToFitFallsBackToTheFirstRow(t *testing.T) {
	t.Parallel()
	in, _ := world([]flight{still()}, 12, []int{1})
	o := compute(in)
	pl := place(t, o, in, 0)
	if pl.Method != MethodFirstRow || pl.Confidence != Low || pl.StartMs != in.radios[0].startMs || pl.Correlation != nil || pl.ResidualUs != nil {
		t.Fatalf("%+v", pl)
	}
	if len(o.packs.List) != 1 || o.packs.List[0].PowerOnFrom != MethodFirstRow {
		t.Errorf("%+v", o.packs)
	}
}

func TestARadioLogOfAnotherFlightFitsNothingAndSaysSo(t *testing.T) {
	t.Parallel()
	// The radio log and the blackbox log are of different flights.
	rl := synthRadio(moving(1), 1_797_053_853_450, 30, true)
	bl := synthBox(moving(7), 1, 0.04, 80, 30)
	in := input{radios: []*radio{radioOf("r.csv", rl)}, boxes: []*box{boxOf("b.bbl", true, bl)}}
	pl := place(t, compute(in), in, 0)
	if pl.Method != MethodFirstRow || pl.Confidence != Low {
		t.Fatalf("%+v", pl)
	}
	var weak int
	for _, n := range pl.Notes {
		if strings.Contains(n, "does not place the log") || strings.Contains(n, "do not place the log") {
			weak++
		}
	}
	if weak != 2 {
		t.Errorf("notes %v", pl.Notes)
	}
}

func TestAFlatLogJoinsThePackItsPowerOnIsNear(t *testing.T) {
	t.Parallel()
	// Two packs, and a still arm between flights of the second.
	in, _ := world([]flight{moving(1), moving(2), still(), moving(3)}, 12, []int{1, 3})
	o := compute(in)
	if len(o.packs.List) != 2 {
		t.Fatalf("%d packs: %+v", len(o.packs.List), o.packs)
	}
	if got := []int{place(t, o, in, 0).Pack, place(t, o, in, 1).Pack, place(t, o, in, 2).Pack, place(t, o, in, 3).Pack}; !slices.Equal(got, []int{1, 2, 2, 2}) {
		t.Fatalf("packs %v", got)
	}
	if pl := place(t, o, in, 2); pl.Method != MethodPackPowerOn || pl.Confidence != Medium {
		t.Errorf("%+v", pl)
	}
}

func TestPackNamesFollowTheSessionFile(t *testing.T) {
	t.Parallel()
	in, _ := world([]flight{moving(1), moving(2), moving(3), moving(4)}, 12, []int{1, 2, 1})
	in.names, in.order = []string{"Amber", "Teal"}, []int{2, 1, 2}
	o := compute(in)
	if o.packs.Status != "named" || o.packs.Measured != 3 || *o.packs.Declared != 3 {
		t.Fatalf("%+v", o.packs)
	}
	var got []string
	for i := range in.boxes {
		got = append(got, place(t, o, in, i).Battery)
	}
	if !slices.Equal(got, []string{"Teal", "Amber", "Amber", "Teal"}) {
		t.Fatalf("batteries %v", got)
	}
	for _, p := range o.packs.List {
		if !p.Proposed || p.Battery == "" {
			t.Errorf("%+v", p)
		}
	}
}

func TestDisagreeingPacksAreReportedAndNotProposed(t *testing.T) {
	t.Parallel()
	in, _ := world([]flight{moving(1), moving(2), moving(3)}, 12, []int{1, 1, 1})
	in.names, in.order = []string{"Amber", "Teal"}, []int{1, 2}
	o := compute(in)
	if o.packs.Status != "disagree" || o.packs.Measured != 3 || *o.packs.Declared != 2 || !strings.Contains(o.packs.Reason, "2 packs") || !strings.Contains(o.packs.Reason, "3") {
		t.Fatalf("%+v", o.packs)
	}
	for _, p := range o.packs.List {
		if p.Proposed || p.Battery != "" {
			t.Errorf("a pack was proposed: %+v", p)
		}
	}
	for i := range in.boxes {
		if b := place(t, o, in, i).Battery; b != "" {
			t.Errorf("log %d was given battery %q", i, b)
		}
	}
	// The placements stand, since they do not depend on the names.
	if len(o.placements) != 3 {
		t.Errorf("%d placements", len(o.placements))
	}
}

func TestNoPackOrderLeavesPacksNumberedButUnnamed(t *testing.T) {
	t.Parallel()
	in, _ := world([]flight{moving(1), moving(2)}, 12, []int{1, 1})
	o := compute(in)
	if o.packs.Status != "unnamed" || o.packs.Declared != nil || o.packs.Reason == "" || !o.packs.List[0].Proposed || o.packs.List[0].Battery != "" {
		t.Fatalf("%+v", o.packs)
	}
}

func TestACopyOfALogIsDroppedAsADuplicate(t *testing.T) {
	t.Parallel()
	const arm = int64(1_797_053_853_450)
	var in input
	var copies []*box
	for i := range 2 {
		f := moving(i + 1)
		in.radios = append(in.radios, radioOf("r.csv", synthRadio(f, arm+int64(i)*40_000, 12, true)))
		in.boxes = append(in.boxes, boxOf("b0"+string(rune('1'+i))+".bbl", true, synthBox(f, 1, 0.04, 80+40*float64(i), 12)))
		// The whole-flash dump repeats each log, with the energy the decoder had
		// summed up by the time it reached it.
		l := synthBox(f, i+1, 0.04, 80+40*float64(i), 12)
		for k := range l.Columns[len(l.Columns)-1].Data {
			l.Columns[len(l.Columns)-1].Data[k] = int64(1000*i + k)
		}
		copies = append(copies, boxOf("all.bbl", false, l))
	}
	in.boxes = append(in.boxes, copies...)
	o := compute(in)
	if len(o.dups) != 2 || len(o.placements) != 2 {
		t.Fatalf("%d duplicates, %d placements, unplaced %v", len(o.dups), len(o.placements), o.unplaced)
	}
	d := o.dups[copies[1].key()]
	if d.Of != "b02.bbl" || d.OfLog != 1 || len(d.ContentHash) != 64 {
		t.Errorf("%+v", d)
	}
}

func TestTwoIdenticalSingleLogFilesKeepTheFirst(t *testing.T) {
	t.Parallel()
	l := synthBox(moving(1), 1, 0.04, 80, 12)
	a, b := boxOf("a.bbl", true, l), boxOf("b.bbl", true, l)
	kept, dups := dedupe([]*box{a, b})
	if len(kept) != 1 || kept[0] != a || dups[b.key()].Of != "a.bbl" {
		t.Fatalf("%v %v", kept, dups)
	}
	// A log that merely resembles another is not a copy.
	if kept, dups := dedupe([]*box{a, boxOf("c.bbl", true, synthBox(moving(2), 1, 0.04, 80, 12))}); len(kept) != 2 || len(dups) != 0 {
		t.Fatalf("%v %v", kept, dups)
	}
}

func TestRadioLogsThatNeverArmedOrHaveNoPartnerAreReported(t *testing.T) {
	t.Parallel()
	in, _ := world([]flight{moving(1), moving(2)}, 12, []int{2})
	// A never-armed log in the middle, a radio log with no blackbox log at the
	// end, and a blackbox log with no radio log in the middle.
	in.radios = slices.Insert(in.radios, 1, radioOf("never.csv", synthRadio(still(), 1_797_053_900_000, 2, false)))
	in.radios = append(in.radios, radioOf("lonely.csv", synthRadio(moving(9), 1_797_054_200_000, 40, true)))
	in.boxes = append(in.boxes, boxOf("z.bbl", true, synthBox(moving(8), 1, 0.04, 500, 25)))
	o := compute(in)
	if len(o.placements) != 2 {
		t.Fatalf("%d placements", len(o.placements))
	}
	status := map[string]string{}
	for _, r := range o.radios {
		status[r.File] = r.Status
	}
	if status["never.csv"] != "never armed" || status["lonely.csv"] != "no blackbox log" || status["r01.csv"] != "paired" {
		t.Fatalf("%v", status)
	}
	if why := o.unplaced[in.boxes[2].key()]; !strings.Contains(why, "no armed radio log pairs") {
		t.Fatalf("unplaced %q", why)
	}
}

func TestPairsDoNotCrossAndNeedAboutTheSameLength(t *testing.T) {
	t.Parallel()
	mk := func(durs ...float64) []*radio {
		var out []*radio
		for _, d := range durs {
			out = append(out, &radio{duration: d})
		}
		return out
	}
	mkb := func(durs ...float64) []*box {
		var out []*box
		for _, d := range durs {
			out = append(out, &box{duration: d})
		}
		return out
	}
	// The radio log of 90 s has no blackbox partner of about its length.
	got := pairUp(mk(30, 90, 60), mkb(31, 61))
	if len(got) != 2 || got[0] != 0 || got[2] != 1 {
		t.Fatalf("%v", got)
	}
	// Equal counts and lengths pair in order.
	got = pairUp(mk(10, 20, 30), mkb(10.5, 19, 31))
	if len(got) != 3 || got[0] != 0 || got[1] != 1 || got[2] != 2 {
		t.Fatalf("%v", got)
	}
	// A radio log may run a few seconds past the blackbox, as a turtle's does.
	if got = pairUp(mk(10.5), mkb(8.5)); len(got) != 1 {
		t.Fatalf("%v", got)
	}
	if got = pairUp(mk(40), mkb(8.5)); len(got) != 0 {
		t.Fatalf("%v", got)
	}
}

func TestAnUnreadableOrEmptyLogIsUnplacedNotDuplicate(t *testing.T) {
	t.Parallel()
	in, _ := world([]flight{moving(1)}, 12, []int{1})
	empty := traces.Log{Index: 1, Info: map[string]string{"unreadable": "true"}, Columns: []traces.Column{}}
	in.boxes = append(in.boxes, boxOf("x.bbl", true, empty), boxOf("y.bbl", true, empty))
	o := compute(in)
	if len(o.dups) != 0 || len(o.placements) != 1 || len(o.unplaced) != 2 {
		t.Fatalf("%v %v %v", o.dups, o.placements, o.unplaced)
	}
}

func TestTheFitMatchesTheLegacyOnTheMath(t *testing.T) {
	t.Parallel()
	// numpy.interp holds the ends and is linear between samples.
	got := interp([]float64{-1, 0, 0.5, 1, 1.5, 2, 3}, []float64{0, 1, 2}, []float64{10, 20, 40})
	want := []float64{10, 10, 15, 20, 30, 40, 40}
	for i := range want {
		if math.Abs(got[i]-want[i]) > 1e-9 {
			t.Errorf("interp %d: %v, want %v", i, got[i], want[i])
		}
	}
	if c := corr([]float64{1, 2, 3}, []float64{2, 4, 6}); math.Abs(c-1) > 1e-12 {
		t.Errorf("corr %v", c)
	}
	if c := corr([]float64{1, 1, 1}, []float64{2, 4, 6}); !math.IsNaN(c) {
		t.Errorf("a constant series correlates: %v", c)
	}
}

func TestLogsPairInFlashOrderWithNumbersReadAsNumbers(t *testing.T) {
	t.Parallel()
	in, truth := world([]flight{moving(1), moving(2), moving(3)}, 12, []int{3})
	// By bytes, btfl_100 and btfl_101 would come before btfl_99, and each log
	// would pair with another flight's radio log.
	for i, name := range []string{"btfl_99.bbl", "btfl_100.bbl", "btfl_101.bbl"} {
		in.boxes[i].file = name
	}
	o := compute(in)
	for i := range truth {
		pl := place(t, o, in, i)
		if pl.RadioFile != in.radios[i].file || pl.Method != MethodThrottle {
			t.Errorf("%s paired with %s by %s", pl.File, pl.RadioFile, pl.Method)
		}
		near(t, pl.File, pl.StartMs, truth[i], 10)
	}
}

func TestALogOnlyInTheWholeFlashDumpPairsInItsPlace(t *testing.T) {
	t.Parallel()
	in, truth := world([]flight{moving(1), moving(2), moving(3)}, 12, []int{3})
	// The dump holds all three logs; only the first and third have a file of
	// their own, so the second is kept from the dump.
	var dump []*box
	for i, b := range in.boxes {
		l := b.log
		l.Index = i + 1
		c := boxOf("btfl_all.bbl", false, l)
		c.digest = b.digest
		dump = append(dump, c)
	}
	in.boxes[0].file, in.boxes[2].file = "btfl_001.bbl", "btfl_003.bbl"
	in.boxes = []*box{in.boxes[0], in.boxes[2], dump[0], dump[1], dump[2]}
	o := compute(in)
	if len(o.dups) != 2 || len(o.placements) != 3 {
		t.Fatalf("%d duplicates, %d placements, unplaced %v", len(o.dups), len(o.placements), o.unplaced)
	}
	for i, k := range []boxKey{{"btfl_001.bbl", 1}, {"btfl_all.bbl", 2}, {"btfl_003.bbl", 1}} {
		pl, ok := o.placements[k]
		if !ok {
			t.Fatalf("%v not placed: %q", k, o.unplaced[k])
		}
		if pl.RadioFile != in.radios[i].file || pl.Method != MethodThrottle {
			t.Errorf("%s log %d paired with %s by %s", pl.File, pl.Log, pl.RadioFile, pl.Method)
		}
		near(t, pl.File, pl.StartMs, truth[i], 10)
	}
}

func TestFlashOrderPutsADumpOnlyLogBeforeTheNextWhenItIsFirst(t *testing.T) {
	t.Parallel()
	a := &box{file: "btfl_002.bbl", index: 1, single: true}
	only := &box{file: "btfl_all.bbl", index: 1}
	copyOfA := &box{file: "btfl_all.bbl", index: 2}
	dups := map[boxKey]Duplicate{copyOfA.key(): {Log: 2, Of: a.file, OfLog: 1}}
	got := flashOrder([]*box{a, only}, []*box{a, only, copyOfA}, dups)
	if len(got) != 2 || got[0] != only || got[1] != a {
		t.Fatalf("%v", got)
	}
}

func TestNaturalCompareReadsDigitRunsAsNumbers(t *testing.T) {
	t.Parallel()
	want := []string{"btfl_9.bbl", "btfl_099.bbl", "btfl_99.bbl", "btfl_101.bbl", "btfl_1000.bbl", "btfl_all.bbl", "btfl_x.bbl"}
	got := slices.Clone(want)
	slices.Reverse(got)
	slices.SortFunc(got, naturalCompare)
	if !slices.Equal(got, want) {
		t.Fatalf("%v", got)
	}
	if naturalCompare("a1", "a1") != 0 || naturalCompare("a01", "a1") == 0 {
		t.Error("equal numbers with other spellings must still order")
	}
}

// fields reads a placement's JSON as a map of its top-level fields.
func fields(t *testing.T, pl Placement) map[string]json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(pl)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestAPlacementCarriesItsOffsetUncertaintyAndTheRightResidual(t *testing.T) {
	t.Parallel()
	in, _ := world([]flight{moving(1), turtle(2), moving(3)}, 12, []int{3})
	o := compute(in)
	if PlacementSchema != "workbench.placement/4" {
		t.Fatal(PlacementSchema)
	}

	thr := place(t, o, in, 0)
	if thr.Method != MethodThrottle || thr.OffsetMs != thr.StartMs-in.radios[0].startMs || thr.OffsetMs != 40 {
		t.Errorf("throttle offset %d, start %d", thr.OffsetMs, thr.StartMs)
	}
	if thr.UncertaintyMs == nil || *thr.UncertaintyMs != 10 || thr.ResidualUs == nil || thr.SticksResidualUs != nil {
		t.Errorf("throttle %v %v %v", thr.UncertaintyMs, thr.ResidualUs, thr.SticksResidualUs)
	}

	// The turtle is placed by the pack: its uncertainty is the pack's spread,
	// the step, and the gap to its own stick fit, and its residual is the sticks'.
	turtle := place(t, o, in, 1)
	m := fields(t, turtle)
	if _, ok := m["residual_us"]; ok || turtle.SticksResidualUs == nil || turtle.ResidualUs != nil {
		t.Errorf("a sticks residual is called a throttle one: %s", m["residual_us"])
	}
	var gap int64
	for _, n := range turtle.Notes {
		if _, err := fmt.Sscanf(n, "the stick fit agrees with the pack's power-on to %d ms", &gap); err == nil {
			break
		}
	}
	want := o.packs.List[0].SpreadMs + 10 + gap
	if turtle.Method != MethodPackPowerOn || turtle.UncertaintyMs == nil || *turtle.UncertaintyMs != want {
		t.Errorf("pack power-on uncertainty %v, want %d (spread %d, gap %d)", turtle.UncertaintyMs, want, o.packs.List[0].SpreadMs, gap)
	}
	if turtle.OffsetMs != turtle.StartMs-in.radios[1].startMs {
		t.Errorf("turtle offset %d", turtle.OffsetMs)
	}

	// Nothing to fit: the uncertainty is unknown and absent.
	in, _ = world([]flight{still()}, 12, []int{1})
	first := place(t, compute(in), in, 0)
	m = fields(t, first)
	for _, k := range []string{"uncertainty_ms", "residual_us", "sticks_residual_us"} {
		if _, ok := m[k]; ok {
			t.Errorf("a first-row placement has %s", k)
		}
	}
	if string(m["offset_ms"]) != "0" || first.Method != MethodFirstRow {
		t.Errorf("first row offset %s", m["offset_ms"])
	}
}

func TestThePlacementsEvidenceKeepsFullPrecision(t *testing.T) {
	t.Parallel()
	in, _ := world([]flight{moving(1)}, 12, []int{1})
	pl := place(t, compute(in), in, 0)
	// The cross-checks are rounded for reading. The placement's own evidence is
	// not: Anam's fixed scale is applied when it becomes a fact.
	if *pl.Correlation == round(*pl.Correlation, 4) || *pl.ResidualUs == round(*pl.ResidualUs, 1) {
		t.Errorf("correlation %v and residual %v look rounded", *pl.Correlation, *pl.ResidualUs)
	}
	if c := pl.CrossChecks[3]; math.Abs(*c.Corr-*pl.Correlation) > 0.00005 || math.Abs(c.RMSUs-*pl.ResidualUs) > 0.05 {
		t.Errorf("cross-check %v %v against %v %v", *c.Corr, c.RMSUs, *pl.Correlation, *pl.ResidualUs)
	}
}

// bump is a smooth punch of the throttle, of a given width, centred on at.
func bump(at, width float64) func(float64) float64 {
	return func(t float64) float64 {
		if x := (t - at) / width; x > -0.5 && x < 0.5 {
			return 300 * (1 + math.Cos(2*math.Pi*x))
		}
		return 0
	}
}

func TestAFitOfOnePunchThatFitsAnotherShiftAsWellDoesNotPlaceTheLog(t *testing.T) {
	t.Parallel()
	// The radio log has two punches, 2.0 s and 3.5 s after its first row. The
	// blackbox log is 1.5 s long, starts 2.8 s after the radio's first row, and
	// holds the second punch only. Its punch is shaped like the radio's first, a
	// touch narrower than the radio's own second, so the throttle fits best
	// 1.5 s early, where its window holds the first punch.
	first, second, own := bump(2.0, 0.4), bump(3.5, 0.42), bump(3.5, 0.4)
	r, b := still(), still()
	r.thr = func(t float64) float64 { return 1000 + first(t) + second(t) }
	b.thr = func(t float64) float64 { return 1000 + own(t) }
	const armMs = int64(1_797_053_853_450)
	in := input{radios: []*radio{radioOf("r.csv", synthRadio(r, armMs, 5, true))},
		boxes: []*box{boxOf("b.bbl", true, synthBox(b, 1, 2.8, 80, 1.5))}}
	a := &arm{radio: in.radios[0], box: in.boxes[0], pack: -1}
	p, err := newPair(a.radio.log, a.box.log)
	if err != nil {
		t.Fatal(err)
	}
	f, ok := p.search([]int{throttle})
	if !ok || math.Abs(f.shift-1.3) > 0.011 || f.score < minThrottleCorr || f.score-f.runnerUp >= minPeakMargin {
		t.Fatalf("the test does not set up an ambiguous fit: %+v", f)
	}
	o := compute(in)
	pl := place(t, o, in, 0)
	if pl.Method == MethodThrottle {
		t.Fatalf("placed by the throttle at %d ms after the first row, truth 2800: %+v", pl.OffsetMs, pl)
	}
	if !slices.ContainsFunc(pl.Notes, func(n string) bool { return strings.Contains(n, "does not say which shift is right") }) {
		t.Errorf("notes %v", pl.Notes)
	}
}

func TestAStickFitThePackDoesNotExplainSaysWhichPackTheLogStaysIn(t *testing.T) {
	t.Parallel()
	in, truth := world([]flight{moving(1), turtle(2), moving(3)}, 12, []int{3})
	// The turtle's FC clock reads 200 ms more than the pack's would give it, so
	// the pack places it 200 ms late and its own stick fit does not agree.
	tc := in.boxes[1].log.Columns[0]
	for i := range tc.Data {
		tc.Data[i] += 200_000
	}
	o := compute(in)
	pl := place(t, o, in, 1)
	near(t, "turtle", pl.StartMs, truth[1], 10)
	if pl.Method != MethodSticks || pl.Pack != 1 {
		t.Fatalf("%+v", pl)
	}
	if !slices.ContainsFunc(pl.Notes, func(n string) bool {
		return strings.Contains(n, "does not explain this log") && strings.Contains(n, "stays in pack 1")
	}) {
		t.Errorf("notes %v", pl.Notes)
	}
}

func TestRadioTracesWithoutExactlyOneLogAreAFailureNotASilence(t *testing.T) {
	t.Parallel()
	l := synthRadio(moving(1), 1_797_053_853_450, 5, true)
	for _, n := range []int{0, 2} {
		if _, err := readRadio("r.csv", "s", traces.File{Logs: slices.Repeat([]traces.Log{l}, n)}); err == nil || !strings.Contains(err.Error(), "not one") {
			t.Errorf("%d logs: %v", n, err)
		}
	}
	rd, err := readRadio("r.csv", "s", traces.File{Logs: []traces.Log{l}})
	if err != nil || !rd.armed || rd.startMs != 1_797_053_853_450 || rd.duration != 5 {
		t.Fatalf("%+v %v", rd, err)
	}
}

// spoil sets the first n cells of a column to no reading.
func spoil(t *testing.T, l traces.Log, name string, n int) {
	t.Helper()
	c, ok := l.Column(name)
	if !ok {
		t.Fatalf("no %s", name)
	}
	for i := range n {
		c.Data[i] = traces.Missing
	}
}

func TestLeadingMissingSticksDoNotMoveThePlacement(t *testing.T) {
	t.Parallel()
	for _, side := range []string{"radio", "blackbox"} {
		t.Run(side, func(t *testing.T) {
			t.Parallel()
			leadingMissing(t, side)
		})
	}
}

// leadingMissing leaves the first second of one side's roll stick without a
// reading and checks the log is still placed where it is.
func leadingMissing(t *testing.T, side string) {
	t.Helper()
	in, truth := world([]flight{moving(1)}, 12, []int{1})
	if side == "radio" {
		spoil(t, in.radios[0].log, "stick_roll", 10) // the first second of radio rows
	} else {
		spoil(t, in.boxes[0].log, "rc_roll", 200) // the first second of frames
	}
	pl := place(t, compute(in), in, 0)
	if pl.Method != MethodThrottle {
		t.Fatalf("%+v", pl)
	}
	near(t, "start", pl.StartMs, truth[0], 10)
	near(t, "offset", pl.OffsetMs, 40, 10)
}

func TestAFullDumpOrdersTheLogsOfAnEarlierPartialDump(t *testing.T) {
	t.Parallel()
	in, truth := world([]flight{moving(1), moving(2), moving(3), moving(4)}, 12, []int{4})
	singles := slices.Clone(in.boxes)
	// segment is log i of a dump, holding flight k.
	segment := func(file string, index, k int) *box {
		l := singles[k].log
		l.Index = index
		b := boxOf(file, false, l)
		b.digest = singles[k].digest
		return b
	}
	// Flights A and D have files of their own. An earlier partial dump holds B
	// and C, so they are kept from it, and a later full dump repeats all four,
	// so every log of it is a duplicate. By name, B and C would follow D.
	a, d := in.boxes[0], in.boxes[3]
	a.file, d.file = "btfl_001.bbl", "btfl_004.bbl"
	in.boxes = []*box{a, d,
		segment("dump_a.bbl", 1, 1), segment("dump_a.bbl", 2, 2),
		segment("dump_b.bbl", 1, 0), segment("dump_b.bbl", 2, 1), segment("dump_b.bbl", 3, 2), segment("dump_b.bbl", 4, 3)}
	o := compute(in)
	if len(o.dups) != 4 || len(o.placements) != 4 {
		t.Fatalf("%d duplicates, %d placements, unplaced %v", len(o.dups), len(o.placements), o.unplaced)
	}
	for i, k := range []boxKey{{"btfl_001.bbl", 1}, {"dump_a.bbl", 1}, {"dump_a.bbl", 2}, {"btfl_004.bbl", 1}} {
		pl, ok := o.placements[k]
		if !ok {
			t.Fatalf("%v not placed: %q", k, o.unplaced[k])
		}
		if pl.RadioFile != in.radios[i].file || pl.Method != MethodThrottle {
			t.Errorf("%s log %d paired with %s by %s", pl.File, pl.Log, pl.RadioFile, pl.Method)
		}
		near(t, pl.File, pl.StartMs, truth[i], 10)
	}
}

func TestDumpsThatDisagreeStillGiveEveryLogOnce(t *testing.T) {
	t.Parallel()
	x := &box{file: "x.bbl", index: 1, single: true}
	y := &box{file: "y.bbl", index: 1, single: true}
	// One dump says y then x, against the names: a cycle, broken by name.
	d1 := &box{file: "d.bbl", index: 1}
	d2 := &box{file: "d.bbl", index: 2}
	dups := map[boxKey]Duplicate{d1.key(): {Of: "y.bbl", OfLog: 1}, d2.key(): {Of: "x.bbl", OfLog: 1}}
	got := flashOrder([]*box{x, y}, []*box{x, y, d1, d2}, dups)
	if len(got) != 2 || got[0] == got[1] {
		t.Fatalf("%v", got)
	}
}

// When dumps contradict, the cycle is broken at a log on it. Here one dump holds
// P, Q, A and a later one Q, P, so P and Q are on a cycle, and A, a log of its
// own that sorts first, only follows them. Taking A for sorting first would put
// it ahead of P and Q, against the dump that holds it last.
func TestACycleBetweenDumpsIsBrokenAtALogOnTheCycle(t *testing.T) {
	t.Parallel()
	a := &box{file: "a.bbl", index: 1, single: true}
	p := &box{file: "d1.bbl", index: 1}
	q := &box{file: "d1.bbl", index: 2}
	d1a := &box{file: "d1.bbl", index: 3} // A again, in the first dump
	d2q := &box{file: "d2.bbl", index: 1}
	d2p := &box{file: "d2.bbl", index: 2}
	dups := map[boxKey]Duplicate{
		d1a.key(): {Log: 3, Of: a.file, OfLog: 1},
		d2q.key(): {Log: 1, Of: q.file, OfLog: 2},
		d2p.key(): {Log: 2, Of: p.file, OfLog: 1},
	}
	got := flashOrder([]*box{a, p, q}, []*box{a, p, q, d1a, d2q, d2p}, dups)
	if len(got) != 3 || got[0] != p || got[1] != q || got[2] != a {
		var names []string
		for _, b := range got {
			names = append(names, fmt.Sprintf("%s/%d", b.file, b.index))
		}
		t.Fatalf("order %v, want d1.bbl/1 d1.bbl/2 a.bbl/1", names)
	}
}

// A cycle that another cycle feeds is not where to break: its logs come after
// the ones that feed it, and name order alone would put P first.
func TestACycleFedByAnotherCycleWaitsForIt(t *testing.T) {
	t.Parallel()
	p, q := &box{file: "p.bbl", index: 1}, &box{file: "q.bbl", index: 1}
	x, y := &box{file: "x.bbl", index: 1}, &box{file: "y.bbl", index: 1}
	g := &flashGraph{next: map[*box]map[*box]bool{}, before: map[*box]int{}}
	for _, e := range [][2]*box{{x, y}, {y, x}, {y, p}, {p, q}, {q, p}} {
		g.edge(e[0], e[1])
	}
	got := g.sort([]*box{p, q, x, y})
	if len(got) != 4 || got[0] != x || got[1] != y || got[2] != p || got[3] != q {
		t.Fatalf("order %v, want x y p q", got)
	}
}

func TestARadioStickTheBlackboxShowsStillRulesOutHigh(t *testing.T) {
	t.Parallel()
	in, _ := world([]flight{moving(1)}, 12, []int{1})
	// The blackbox's roll never moves while the radio's does.
	c, _ := in.boxes[0].log.Column("rc_roll")
	for i := range c.Data {
		c.Data[i] = 0
	}
	pl := place(t, compute(in), in, 0)
	if roll := pl.CrossChecks[0]; !roll.Moves || roll.Corr != nil {
		t.Fatalf("%+v", roll)
	}
	if pl.Method != MethodThrottle || pl.Confidence != Medium {
		t.Fatalf("%s at %s", pl.Method, pl.Confidence)
	}
}

func TestConfidenceComparesTheCorrelationBeforeRounding(t *testing.T) {
	t.Parallel()
	shown := 0.9 // what 0.89996 rounds to in the report
	pl := Placement{Method: MethodThrottle, CrossChecks: []Agreement{
		{Axis: "roll", Moves: true, Corr: &shown, corr: 0.89996},
		{Axis: "pitch"}, {Axis: "yaw"}, {Axis: "throttle", Moves: true},
	}}
	if got := confidence(pl, &pack{}, &arm{thr: &fit{score: 0.995}}); got != Medium {
		t.Fatalf("a roll under 0.9 before rounding gave %s", got)
	}
}

func TestATimeColumnWithNoRowsIsNotReportedMissing(t *testing.T) {
	t.Parallel()
	flat := synthRadio(moving(1), 1_797_053_853_450, 5, true)
	// Take the rows out of the clock column and leave the column in the log.
	empty := flat
	empty.Columns = slices.Clone(flat.Columns)
	for i, c := range empty.Columns {
		if c.Name == "time_ms" {
			c.Data = nil
			empty.Columns[i] = c
		}
	}
	_, err := newPair(empty, synthBox(moving(1), 1, 0, 0, 5))
	if err == nil || !strings.Contains(err.Error(), "time_ms column has no rows") || strings.Contains(err.Error(), "no time_ms column") {
		t.Errorf("a clock column with no rows: %v", err)
	}
	gone := flat
	gone.Columns = slices.DeleteFunc(slices.Clone(flat.Columns), func(c traces.Column) bool { return c.Name == "time_ms" })
	if _, err = newPair(gone, synthBox(moving(1), 1, 0, 0, 5)); err == nil || !strings.Contains(err.Error(), "no time_ms column") {
		t.Errorf("a missing clock column: %v", err)
	}
}

func synthBlockedRadio(f flight, startMs int64, preBlockedS, preReadyS, armedS, postBlockedS float64) traces.Log {
	totalS := preBlockedS + preReadyS + armedS + postBlockedS
	n := int(math.Round(totalS*10)) + 1
	var t, fm, r, p, y, th []int64
	armStart := preBlockedS + preReadyS
	armEnd := armStart + armedS
	for i := range n {
		tau := float64(i) * 0.1
		t = append(t, startMs+int64(i)*100)
		switch {
		case tau < preBlockedS || tau > armEnd+1e-9:
			fm = append(fm, 0) // ANGL!
			r, p, y, th = append(r, 1500), append(p, 1500), append(y, 1500), append(th, 988)
		case tau < armStart:
			fm = append(fm, 1) // ANGL*
			r, p, y, th = append(r, 1500), append(p, 1500), append(y, 1500), append(th, 988)
		default:
			ft := tau - armStart
			fm = append(fm, 2) // ANGL
			r = append(r, int64(math.Round(1500+f.roll(ft))))
			p = append(p, int64(math.Round(1500+f.pitch(ft))))
			y = append(y, int64(math.Round(1500+f.yaw(ft))))
			th = append(th, int64(math.Round(f.thr(ft))))
		}
	}
	fmc := column("fm", "", traces.I32, fm)
	fmc.Strings = []string{"ANGL!", "ANGL*", "ANGL"}
	return traces.Log{Index: 1, Rows: n, DurationUs: int64(n-1) * 100_000, Columns: []traces.Column{
		column("time_ms", "ms", traces.I64, t), fmc,
		column("stick_roll", "us", traces.I32, r), column("stick_pitch", "us", traces.I32, p),
		column("stick_throttle", "us", traces.I32, th), column("stick_yaw", "us", traces.I32, y),
	}}
}

func TestRadioLogWithBlockedTailOrPrefixPairsAndPlaces(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                 string
		preBlocked, preReady float64
		armedS, postBlocked  float64
		wantShiftMs          int64
	}{
		{"blocked tail", 0, 0.2, 4.4, 15.0, 200},
		{"blocked prefix", 10.0, 0.2, 5.0, 0, 10200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := moving(1)
			startMs := int64(1_797_053_853_000)
			rlog := synthBlockedRadio(f, startMs, tc.preBlocked, tc.preReady, tc.armedS, tc.postBlocked)
			blog := synthBox(f, 1, 0, 5, tc.armedS)
			rd, err := readRadio("radio/log.csv", "sha-r", traces.File{Logs: []traces.Log{rlog}})
			if err != nil {
				t.Fatal(err)
			}
			if math.Abs(rd.duration-tc.armedS) > 0.15 {
				t.Fatalf("armed duration = %.2f, want ~%.2f", rd.duration, tc.armedS)
			}
			in := input{
				radios: []*radio{rd},
				boxes:  []*box{{file: "blackbox/btfl_014.bbl", sha: "sha-b", index: 1, digest: "d1", log: blog, single: true, duration: tc.armedS}},
			}
			out := compute(in)
			if len(out.unplaced) != 0 {
				t.Fatalf("unexpected unplaced: %v", out.unplaced)
			}
			pl := place(t, out, in, 0)
			if pl.Method != MethodThrottle {
				t.Fatalf("method = %s, want %s", pl.Method, MethodThrottle)
			}
			wantStart := startMs + tc.wantShiftMs
			if abs(pl.StartMs-wantStart) > 30 {
				t.Fatalf("startMs = %d, want %d (diff %d ms)", pl.StartMs, wantStart, pl.StartMs-wantStart)
			}
		})
	}
}
