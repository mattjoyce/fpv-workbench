package align

import (
	"context"
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/spectrum"
)

func TestASyntheticCraftIsPlacedWhereItWas(t *testing.T) {
	t.Parallel()
	spec := synthRecording()
	r, err := fitTone(context.Background(), prepare(spec), synthToneLogs(synthFlights()))
	if err != nil {
		t.Fatal(err)
	}
	if r.Reason != "" || r.Session == nil {
		t.Fatalf("%+v", r)
	}
	truth := float64(synthBase) + synthRecAt*1000
	if d := r.Session.StartMs - truth; math.Abs(d) > 20 {
		t.Fatalf("the recording was placed %.0f ms from where it was", d)
	}
	if r.Session.ScoreZ < minSessionZ+4 || r.Session.MarginZ < minSessionMargin+3 {
		t.Fatalf("score %.1f margin %.1f", r.Session.ScoreZ, r.Session.MarginZ)
	}
	// The multiples that carry the sound are weighed and the rest are not.
	for _, h := range r.Harmonics {
		want := h.Multiple <= 3
		if (h.Weight > 0) != want {
			t.Errorf("multiple %d has weight %.3f", h.Multiple, h.Weight)
		}
	}
	// Every log is fitted on its own and agrees with the others to a hop or two.
	placed := 0
	for _, lf := range r.Logs {
		if lf.Tried && lf.Peak && lf.ScoreZ >= minLogZ && lf.MarginZ >= minLogMargin {
			placed++
			if d := lf.StartMs - truth; math.Abs(d) > 30 {
				t.Errorf("log %d put the recording %.0f ms from where it was", lf.li, d)
			}
		}
	}
	if placed != 3 {
		t.Fatalf("%d logs placed it, %+v", placed, r.Logs)
	}
	if got := r.Continuous; len(got) == 0 || !containsNear(got, 1, 0.15) || !containsNear(got, 3, 0.15) {
		t.Errorf("the scan of continuous multiples found %v, and the lines are on 1, 2 and 3", got)
	}
}

func containsNear(xs []float64, v, tol float64) bool {
	for _, x := range xs {
		if math.Abs(x-v) <= tol {
			return true
		}
	}
	return false
}

func TestTheFitIsTheSameEveryTime(t *testing.T) {
	t.Parallel()
	p := prepare(synthRecording())
	a, err := fitTone(context.Background(), p, synthToneLogs(synthFlights()))
	if err != nil {
		t.Fatal(err)
	}
	b, err := fitTone(context.Background(), p, synthToneLogs(synthFlights()))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("two fits of the same values differ:\n%+v\n%+v", a.Session, b.Session)
	}
}

// Another session's logs are not the recording's, and the fit says so. The
// control reads the best wrong score and margin on every run and fails if either
// comes within a set distance of its bar, as the clip fit's does, so a change
// that lets chance through shows here before it places anything.
func TestNegativeControlAnotherSessionsLogsDoNotPlaceTheRecording(t *testing.T) {
	t.Parallel()
	const (
		scoreRoom  = 2.0 // the wrong fit's score must be this far under its bar
		marginRoom = 0.5
	)
	p := prepare(synthRecording())
	other := []synthFlight{{synthBase + 5_000, 55, 11}, {synthBase + 100_000, 50, 12}, {synthBase + 170_000, 45, 13}}
	r, err := fitTone(context.Background(), p, synthToneLogs(other))
	if err != nil {
		t.Fatal(err)
	}
	if r.Session == nil {
		t.Fatalf("no fit was made: %s", r.Detail)
	}
	t.Logf("best wrong fit: score %.2f (bar %.1f), margin %.2f (bar %.1f), weights %v", r.Session.ScoreZ, minSessionZ, r.Session.MarginZ, minSessionMargin, r.Weights)
	if r.Session.ScoreZ >= minSessionZ-scoreRoom {
		t.Errorf("the wrong logs score %.2f, within %.1f of the bar %.1f", r.Session.ScoreZ, scoreRoom, minSessionZ)
	}
	if r.Session.MarginZ >= minSessionMargin-marginRoom {
		t.Errorf("the wrong logs' margin is %.2f, within %.1f of the bar %.1f", r.Session.MarginZ, marginRoom, minSessionMargin)
	}
}

func TestARecordingTooShortToFitIsUnplacedWithItsReason(t *testing.T) {
	t.Parallel()
	short := synthRecording()
	short.Recording.Frames = 120_000 // 2.5 s, as 261209_002.WAV is
	short.Frames = 94
	short.Data = short.Data[:94*short.Bins]
	r, err := fitTone(context.Background(), prepare(short), synthToneLogs(synthFlights()))
	if err != nil || r.Reason != ReasonTooShort {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestLogsThatLeaveLessThanThirtySecondsOfArmedFlightPlaceNothing(t *testing.T) {
	t.Parallel()
	little := []synthFlight{{synthBase, 12, 1}, {synthBase + 40_000, 14, 2}}
	r, err := fitTone(context.Background(), prepare(synthRecording()), synthToneLogs(little))
	if err != nil || r.Reason != ReasonNoArmOverlap {
		t.Fatalf("%+v %v", r.Reason, err)
	}
}

func TestPlacementsCarryTheChainAndTheRecordersClock(t *testing.T) {
	t.Parallel()
	fl := synthFlights()
	boxes := synthBoxes(fl, synthPoles)
	var logs []clipBox
	for i, b := range boxes {
		u := int64(10)
		logs = append(logs, clipBox{box: b, pl: Placement{StartMs: fl[i].startMs, OffsetMs: -7 * int64(i+1), UncertaintyMs: &u, Method: MethodThrottle, RadioFile: "r.csv"}})
	}
	in := input{offset: "+11:00"}
	res := Result{Job: AudioJob, File: "audio/261212_001.WAV", SHA256: strings.Repeat("a", 64)}
	loaded := loaded{spec: ptr(synthRecording())}
	in.placeAudioResult(context.Background(), &res, loaded, logs)
	a := res.Audio
	if res.Status != StatusOK || a == nil || a.Outcome != "placed" || a.Confidence != High || len(res.AudioPlacements) != 3 {
		t.Fatalf("%+v %+v", res.Status, a)
	}
	truth := synthBase + int64(synthRecAt*1000)
	for _, p := range res.AudioPlacements {
		if p.Schema != "workbench.placement/4" || p.Kind != "audio" || p.Method != MethodMotorTone || p.File != res.File {
			t.Errorf("%+v", p)
		}
		if math.Abs(float64(p.StartMs-truth)) > 30 {
			t.Errorf("start %d is %d ms from the truth", p.StartMs, p.StartMs-truth)
		}
		// The offset is the recording's first sample less the log's first frame.
		if p.OffsetMs != p.StartMs-p.ReferenceStartMs {
			t.Errorf("offset %d, start %d, log start %d", p.OffsetMs, p.StartMs, p.ReferenceStartMs)
		}
		if p.ChainUncertaintyMs == nil || *p.ChainUncertaintyMs != p.UncertaintyMs+10 {
			t.Errorf("chain %v, own %d", p.ChainUncertaintyMs, p.UncertaintyMs)
		}
		if p.UncertaintyMs < 13 || p.RateBasis != BasisAssumed || p.RatePPM != nil || p.RunnerUpOffsetMs == nil {
			t.Errorf("%+v", p)
		}
		// The header reads synthHeader seconds after the placed start: the recorder's
		// clock is ahead of the radio's, and the offset is positive.
		if p.HeaderOffsetMs == nil || math.Abs(float64(*p.HeaderOffsetMs)-synthHeader*1000) > 40 {
			t.Errorf("header offset %v ms, want %.0f", ptrOr(p.HeaderOffsetMs), synthHeader*1000)
		}
		if len(p.Notes) == 0 || !strings.Contains(p.Notes[0], "travel time") {
			t.Errorf("notes %v", p.Notes)
		}
	}
	if a.Start == "" || a.FromFile == "" || a.SpreadMs == nil || *a.SpreadMs > 40 || a.PolePairs != 6 || !strings.Contains(a.PolesFrom, "motor_poles 12") {
		t.Errorf("%+v", a)
	}
	if len(a.Logs) != 3 || !a.Logs[0].InFit || !a.Logs[0].Placed {
		t.Errorf("%+v", a.Logs)
	}
	if a.Search == nil || a.Search.StepMs != 100 || a.Search.MinOverlapS != 30 || a.Search.Tried == 0 || len(a.Harmonics) != nHarmonics {
		t.Errorf("%+v", a.Search)
	}
}

func ptr[T any](v T) *T { return &v }

func ptrOr(p *int64) any {
	if p == nil {
		return "none"
	}
	return *p
}

func TestNothingInTheFitAssumesPolesOrBlades(t *testing.T) {
	t.Parallel()
	// The same eRPM under 14 poles is a rotation 6/7 of the one under 12, and the
	// log says which it is.
	fl := synthFlights()[:1]
	b12 := synthBoxes(fl, 12)[0]
	b14 := synthBoxes(fl, 14)[0]
	l12, err := newToneLog(b12, Placement{StartMs: fl[0].startMs})
	if err != nil {
		t.Fatal(err)
	}
	l14, err := newToneLog(b14, Placement{StartMs: fl[0].startMs})
	if err != nil {
		t.Fatal(err)
	}
	// b14 was made from rotations, so its eRPM is 7/6 of b12's and its rotation is the same.
	if d := math.Abs(float64(l12.rot[0][400] - l14.rot[0][400])); d > 0.5 {
		t.Fatalf("the same flight read under its own poles differs by %.2f Hz", d)
	}
	same := synthBoxes(fl, 12)[0]
	same.log.Info["motor_poles"] = "14"
	l, err := newToneLog(same, Placement{StartMs: fl[0].startMs})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := float64(l.rot[0][400]), float64(l12.rot[0][400])*6/7; math.Abs(got-want) > 0.5 {
		t.Fatalf("under 14 poles the rotation is %.2f, want %.2f", got, want)
	}
}

func TestALogWithNoSpeedToFitWithIsNamed(t *testing.T) {
	t.Parallel()
	fl := synthFlights()[:1]
	for name, edit := range map[string]func(b *box){
		"no poles":  func(b *box) { delete(b.log.Info, "motor_poles") },
		"odd poles": func(b *box) { b.log.Info["motor_poles"] = "13" },
		"zero eRPM": func(b *box) {
			clear(b.log.Columns[1].Data)
			clear(b.log.Columns[2].Data)
			clear(b.log.Columns[3].Data)
			clear(b.log.Columns[4].Data)
		},
		"no eRPM cols": func(b *box) { b.log.Columns = b.log.Columns[:1] },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := synthBoxes(fl, 12)[0]
			edit(b)
			_, err := newToneLog(b, Placement{})
			if err == nil || !strings.Contains(err.Error(), "no eRPM") {
				t.Fatalf("%v", err)
			}
		})
	}
	// Every log of a session with none leaves the recording unplaced, with no-erpm,
	// and the file is ok.
	b := synthBoxes(fl, 12)[0]
	delete(b.log.Info, "motor_poles")
	u := int64(5)
	logs := []clipBox{{box: b, pl: Placement{StartMs: fl[0].startMs, UncertaintyMs: &u}}}
	res := Result{Job: AudioJob, File: "w.WAV", SHA256: strings.Repeat("a", 64)}
	(input{}).placeAudioResult(context.Background(), &res, loaded{spec: ptr(synthRecording())}, logs)
	if res.Status != StatusOK || res.Audio.Outcome != "unplaced" || res.Audio.Reason != ReasonNoERPM || res.Audio.HeaderStart == "" {
		t.Fatalf("%+v %+v", res.Status, res.Audio)
	}
}

func TestARecordingWithNoLogPlacedIsUnplaced(t *testing.T) {
	t.Parallel()
	res := Result{Job: AudioJob, File: "w.WAV"}
	(input{}).placeAudioResult(context.Background(), &res, loaded{spec: ptr(synthRecording())}, nil)
	if res.Status != StatusOK || res.Audio.Reason != ReasonNoArmOverlap {
		t.Fatalf("%+v", res.Audio)
	}
	short := synthRecording()
	short.Recording.Frames = 120_000
	res = Result{Job: AudioJob, File: "261209_002.WAV"}
	(input{}).placeAudioResult(context.Background(), &res, loaded{spec: &short}, nil)
	if res.Status != StatusOK || res.Audio.Reason != ReasonTooShort || !strings.Contains(res.Audio.Detail, "2.5 s") {
		t.Fatalf("%+v", res.Audio)
	}
}

func TestTheRecordersClockRateIsUsedOnlyWhenFarApartLogsSettleIt(t *testing.T) {
	t.Parallel()
	mk := func(mid, start, sigma float64) logFit { return logFit{MidS: mid, StartMs: start, SigmaMs: sigma} }
	// A constant over 1200 s: the clock is taken to be true.
	if rate, ppm := recorderRate([]logFit{mk(100, 5000, 5), mk(700, 5001, 5), mk(1300, 4999, 5)}); ppm != nil || rate != 1 {
		t.Fatalf("%v %v", rate, ppm)
	}
	// A line of 100 ms over 1200 s, far more than the fits can tell.
	rate, ppm := recorderRate([]logFit{mk(100, 5008, 5), mk(700, 5058, 5), mk(1300, 5108, 5)})
	if ppm == nil || math.Abs(*ppm-83.3) > 2 || math.Abs(rate-1.0000833) > 1e-6 {
		t.Fatalf("%v %v", rate, ppm)
	}
	// Logs that are less than 600 s apart settle nothing.
	if _, ppm := recorderRate([]logFit{mk(100, 5000, 5), mk(500, 5100, 5)}); ppm != nil {
		t.Fatal("two logs 400 s apart settled a rate")
	}
}

func TestPeakFindsTheTopOfAParabolaBetweenSteps(t *testing.T) {
	t.Parallel()
	step := 0.005
	score := make([]float64, 61)
	for i := range score {
		x := float64(i)*step - 0.1423
		score[i] = 7 - 40*x*x
	}
	at, h, curv, ok := peak(score, step, 0.03)
	if !ok || math.Abs(at-0.1423) > 1e-6 || math.Abs(h-7) > 1e-6 || math.Abs(curv-80) > 1e-3 {
		t.Fatalf("%v %v %v %v", at, h, curv, ok)
	}
}

func TestAShortOverlapDoesNotMakeAStrongShift(t *testing.T) {
	t.Parallel()
	// The mean of few lines varies more than the mean of many, so the same mean
	// stands for less where the count is low.
	var sum, cnt []float64
	var ok []bool
	for i := 0; i < 50; i++ {
		mean := 4.9 + 0.2*float64(i%2)
		sum, cnt, ok = append(sum, mean*100), append(cnt, 100), append(ok, true)
	}
	sum, cnt, ok = append(sum, 7*4), append(cnt, 4), append(ok, true)
	s := standardize(sum, cnt, ok)
	raw := (7 - s.med) / (s.sd / math.Sqrt(1)) // the score the mean would have with a count of 100
	if got := s.z[50]; !(got < raw/3) || got <= 0 {
		t.Fatalf("a mean of 7 over 4 lines scored %.2f, against %.2f over 100", got, raw)
	}
}

func TestPoolTakesTheGreatestLevelWithinTheTolerance(t *testing.T) {
	t.Parallel()
	f := spectrum.File{Header: spectrum.Header{Bins: 683, Frames: 1}, Data: make([]byte, 683)}
	w := newWhitener(&prepared{File: f, med: make([]uint8, 683)}, 0.02)
	x := make([]float32, 683)
	x[300] = 9
	w.pool(x)
	// 2 per cent of 300 is 6 bins either side, and a little more above, where the bin is higher.
	for b := 290; b < 312; b++ {
		want := float32(0)
		if b >= 294 && b <= 307 {
			want = 9
		}
		if x[b] != want {
			t.Fatalf("bin %d is %v, want %v", b, x[b], want)
		}
	}
}

// One log that puts the recording elsewhere is left out and says so, and the
// others keep their uncertainties and their agreement.
func TestOneOutlierLogIsCaughtAndDoesNotWidenTheOthers(t *testing.T) {
	t.Parallel()
	fl := synthFlights()
	boxes := synthBoxes(fl, synthPoles)
	var logs []clipBox
	for i, b := range boxes {
		start := fl[i].startMs
		if i == 2 {
			start += 700 // this log's own placement on the radio clock is wrong
		}
		u := int64(10)
		logs = append(logs, clipBox{box: b, pl: Placement{StartMs: start, UncertaintyMs: &u, Method: MethodThrottle, RadioFile: "r.csv"}})
	}
	res := Result{Job: AudioJob, File: "w.WAV", SHA256: strings.Repeat("a", 64)}
	(input{}).placeAudioResult(context.Background(), &res, loaded{spec: ptr(synthRecording())}, logs)
	a := res.Audio
	if a.Outcome != "placed" || len(res.AudioPlacements) != 2 {
		t.Fatalf("%s %s %d placements: %+v", a.Outcome, a.Detail, len(res.AudioPlacements), a.Logs)
	}
	if a.Logs[2].Placed || !strings.Contains(a.Logs[2].Why, "left out") || !a.Logs[0].Placed || !a.Logs[1].Placed {
		t.Fatalf("%+v", a.Logs)
	}
	// The two that agree are as certain as they were without the outlier: the spread is theirs.
	for _, p := range res.AudioPlacements {
		if p.UncertaintyMs > 150 {
			t.Errorf("the outlier widened an uncertainty to %d ms", p.UncertaintyMs)
		}
	}
}

func TestLogsThatDisagreeBeyondTheirOwnUncertaintiesAreLow(t *testing.T) {
	t.Parallel()
	pls := []AudioPlacement{{StartMs: 1000}, {StartMs: 1500}}
	if conf, note := audioConfidence(pls, []int64{40, 40}, 20, false); conf != Low || note == "" {
		t.Fatalf("%s %q", conf, note)
	}
	pls[1].StartMs = 1060
	if conf, _ := audioConfidence(pls, []int64{40, 40}, 20, false); conf != High {
		t.Fatalf("%s", conf)
	}
	if conf, _ := audioConfidence(pls, []int64{40, 40}, 2, false); conf != Medium {
		t.Fatalf("%s", conf)
	}
	if conf, _ := audioConfidence(pls, []int64{40, 40}, 20, true); conf != Low {
		t.Fatalf("%s", conf)
	}
	// Three logs, one far out: the median catches it.
	sum := &AudioSummary{Logs: []AudioLog{{File: "a", Log: 1, Placed: true}, {File: "b", Log: 1, Placed: true}, {File: "c", Log: 1, Placed: true}}}
	tl := []*toneLog{{key: boxKey{"a", 1}}, {key: boxKey{"b", 1}}, {key: boxKey{"c", 1}}}
	placed := []logFit{{li: 0, StartMs: 5000, SigmaMs: 5}, {li: 1, StartMs: 5010, SigmaMs: 5}, {li: 2, StartMs: 5900, SigmaMs: 5}}
	kept, noMajority := rejectOutliers(sum, placed, tl, 13)
	if len(kept) != 2 || noMajority || sum.Logs[2].Placed {
		t.Fatalf("%+v %v %+v", kept, noMajority, sum.Logs)
	}
	// With the logs split there is no majority, and nothing is dropped.
	placed[1].StartMs = 6800
	if kept, noMajority = rejectOutliers(sum, placed, tl, 13); !noMajority || len(kept) != 3 {
		t.Fatalf("%+v %v", kept, noMajority)
	}
}

// A multiple whose lines all fall above the band has no score, and no NaN
// reaches the report, which a NaN would make unwritable.
func TestAMultipleWithNoLinesInTheBandLeavesTheReportWritable(t *testing.T) {
	t.Parallel()
	fl := synthFlights()
	boxes := synthBoxes(fl, synthPoles)
	var logs []clipBox
	for i, b := range boxes {
		for m := 1; m <= synthMotors; m++ {
			for k := range b.log.Columns[m].Data {
				b.log.Columns[m].Data[k] *= 6 // 1,350 Hz: only the first multiple is under 4 kHz
			}
		}
		u := int64(10)
		logs = append(logs, clipBox{box: b, pl: Placement{StartMs: fl[i].startMs, UncertaintyMs: &u, Method: MethodThrottle, RadioFile: "r.csv"}})
	}
	res := Result{Job: AudioJob, File: "w.WAV", SHA256: strings.Repeat("a", 64)}
	(input{}).placeAudioResult(context.Background(), &res, loaded{spec: ptr(synthRecording())}, logs)
	if res.Status != StatusOK || res.Audio == nil {
		t.Fatalf("%+v", res)
	}
	if _, err := json.Marshal(res); err != nil {
		t.Fatalf("the result cannot be written: %v", err)
	}
	for _, h := range res.Audio.Harmonics {
		if math.IsNaN(h.ScoreZ) || math.IsNaN(h.LevelDB) {
			t.Fatalf("%+v", h)
		}
	}
}

func TestACancelledFitIsInterruptedAndNotFailed(t *testing.T) {
	t.Parallel()
	fl := synthFlights()
	var logs []clipBox
	for i, b := range synthBoxes(fl, synthPoles) {
		logs = append(logs, clipBox{box: b, pl: Placement{StartMs: fl[i].startMs, Method: MethodThrottle}})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res := Result{Job: AudioJob, File: "w.WAV"}
	(input{}).placeAudioResult(ctx, &res, loaded{spec: ptr(synthRecording())}, logs)
	if res.Status != StatusSkipped || !res.RetryMayHelp || res.Audio != nil {
		t.Fatalf("%+v", res)
	}
}
