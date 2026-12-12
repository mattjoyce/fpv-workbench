package align

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// Verdict is what a report says of one blackbox file as a whole: whether every
// log in it is on the radio clock, and how or why not. It is what a caller that
// wants a yes or a no per file, such as status, reads instead of the placements.
type Verdict struct {
	// Placed is true when every log of the file has a placement, or repeats a
	// log of another file that has. A log placed only by taking its first frame
	// for the radio log's first row is not placed: nothing fitted it.
	Placed bool
	// Down is true when the file could not be read because the data root or the
	// decoder did not answer, so nothing is known of it.
	Down bool
	// Reason says how a placed file was placed (method and confidence), or why a
	// file is not placed or not known.
	Reason string
	// RetryMayHelp is true when running again, or extract first, could change it.
	RetryMayHelp bool
}

// Verdicts reads the report file by file: one verdict for each blackbox file,
// by its path in the report. A run that stopped early has none; its Error says
// why.
func (r Report) Verdicts() map[string]Verdict {
	good := map[boxKey]bool{}
	for _, res := range r.Results {
		for _, p := range res.Placements {
			good[boxKey{p.File, p.Log}] = p.Method != MethodFirstRow
		}
	}
	out := map[string]Verdict{}
	for _, res := range r.Results {
		if res.Job == BlackboxJob {
			out[res.File] = res.verdict(good)
		}
	}
	return out
}

// verdict judges one file. good says which logs, by file and number, are placed
// by something that fitted.
func (res Result) verdict(good map[boxKey]bool) Verdict {
	logs := len(res.Placements) + len(res.Duplicates) + len(res.Unplaced)
	switch {
	case res.Status == StatusSkipped:
		return Verdict{Down: res.DependencyDown(), Reason: res.Reason, RetryMayHelp: true}
	case logs == 0 && res.Status != StatusOK:
		return Verdict{Reason: res.Reason, RetryMayHelp: res.RetryMayHelp}
	case logs == 0:
		return Verdict{Reason: "the file holds no logs"}
	}
	type problem struct {
		log  int
		text string
	}
	var problems []problem
	placed := 0
	for _, p := range res.Placements {
		if good[boxKey{p.File, p.Log}] {
			placed++
			continue
		}
		problems = append(problems, problem{p.Log, fmt.Sprintf("log %d fitted nothing, so only the radio log's first row stands in for its start", p.Log)})
	}
	for _, d := range res.Duplicates {
		if good[boxKey{d.Of, d.OfLog}] {
			placed++
			continue
		}
		problems = append(problems, problem{d.Log, fmt.Sprintf("log %d repeats log %d of %s, which is not placed", d.Log, d.OfLog, d.Of)})
	}
	for _, u := range res.Unplaced {
		problems = append(problems, problem{u.Log, fmt.Sprintf("log %d: %s", u.Log, u.Reason)})
	}
	if len(problems) == 0 {
		return Verdict{Placed: true, Reason: res.placedHow()}
	}
	slices.SortFunc(problems, func(a, b problem) int { return cmp.Compare(a.log, b.log) })
	reason := problems[0].text
	if len(problems) > 1 {
		reason += fmt.Sprintf(" (and %d more)", len(problems)-1)
	}
	if placed > 0 {
		reason = fmt.Sprintf("%d of %d logs are placed; %s", placed, logs, reason)
	}
	return Verdict{Reason: reason}
}

// placedHow says how the logs of a file that is placed were placed: the method
// and confidence of one, and for several, how many by each and the weakest
// confidence. A log that repeats another file's is named for where it is placed.
func (res Result) placedHow() string {
	if len(res.Placements) == 0 {
		return fmt.Sprintf("all %d logs repeat logs placed in %s", len(res.Duplicates), duplicateSources(res.Duplicates))
	}
	var how string
	if len(res.Placements) == 1 {
		p := res.Placements[0]
		how = fmt.Sprintf("%s, %s confidence", p.Method, p.Confidence)
	} else {
		var methods []string
		byMethod := map[string]int{}
		weakest := High
		for _, p := range res.Placements {
			if byMethod[p.Method]++; byMethod[p.Method] == 1 {
				methods = append(methods, p.Method)
			}
			if rank(p.Confidence) < rank(weakest) {
				weakest = p.Confidence
			}
		}
		parts := make([]string, len(methods))
		for i, m := range methods {
			parts[i] = fmt.Sprintf("%d %s", byMethod[m], m)
		}
		how = fmt.Sprintf("%d logs placed (%s), weakest confidence %s", len(res.Placements), strings.Join(parts, ", "), weakest)
	}
	if n := len(res.Duplicates); n > 0 {
		how += fmt.Sprintf("; %d more repeat logs placed in %s", n, duplicateSources(res.Duplicates))
	}
	return how
}

// rank orders the confidence levels, weakest first.
func rank(confidence string) int {
	return slices.Index([]string{Low, Medium, High}, confidence)
}
