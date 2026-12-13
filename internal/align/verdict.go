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
	placed := map[boxKey]Placement{}
	for _, res := range r.Results {
		for _, p := range res.Placements {
			placed[boxKey{p.File, p.Log}] = p
		}
	}
	out := map[string]Verdict{}
	for _, res := range r.Results {
		if res.Job == BlackboxJob {
			out[res.File] = res.verdict(placed)
		}
	}
	return out
}

// verdict judges one file. placed holds every placement of the report by file
// and log, so a log that repeats another is judged by that one's placement.
func (res Result) verdict(placed map[boxKey]Placement) Verdict {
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
	// own are the placements of the file's logs, and inherited those of the
	// logs elsewhere that its repeats stand for.
	var own, inherited []Placement
	for _, p := range res.Placements {
		if p.Method != MethodFirstRow {
			own = append(own, p)
			continue
		}
		problems = append(problems, problem{p.Log, fmt.Sprintf("log %d fitted nothing, so only the radio log's first row stands in for its start", p.Log)})
	}
	for _, d := range res.Duplicates {
		if p, ok := placed[boxKey{d.Of, d.OfLog}]; ok && p.Method != MethodFirstRow {
			inherited = append(inherited, p)
			continue
		}
		problems = append(problems, problem{d.Log, fmt.Sprintf("log %d repeats log %d of %s, which is not placed", d.Log, d.OfLog, d.Of)})
	}
	for _, u := range res.Unplaced {
		problems = append(problems, problem{u.Log, fmt.Sprintf("log %d: %s", u.Log, u.Reason)})
	}
	if len(problems) == 0 {
		return Verdict{Placed: true, Reason: res.placedHow(own, inherited)}
	}
	slices.SortFunc(problems, func(a, b problem) int { return cmp.Compare(a.log, b.log) })
	reason := problems[0].text
	if len(problems) > 1 {
		reason += fmt.Sprintf(" (and %d more)", len(problems)-1)
	}
	if n := len(own) + len(inherited); n > 0 {
		reason = fmt.Sprintf("%d of %d logs are placed; %s", n, logs, reason)
	}
	return Verdict{Reason: reason}
}

// placedHow says how the logs of a file that is placed were placed: the method
// and confidence of one, and for several, how many by each and the weakest
// confidence. A log that repeats another file's counts as that log's placement,
// and says where it is placed.
func (res Result) placedHow(own, inherited []Placement) string {
	how := summarize(slices.Concat(own, inherited))
	switch {
	case len(inherited) == 0:
	case len(own) == 0:
		how = fmt.Sprintf("all %d logs repeat logs placed in %s: %s", len(inherited), duplicateSources(res.Duplicates), how)
	default:
		how += fmt.Sprintf("; of these, %d repeat logs placed in %s", len(inherited), duplicateSources(res.Duplicates))
	}
	return how
}

// summarize says how placements were made: the method and confidence of one,
// or a count per method and the weakest confidence of several.
func summarize(ps []Placement) string {
	if len(ps) == 1 {
		return fmt.Sprintf("%s, %s confidence", ps[0].Method, ps[0].Confidence)
	}
	var methods []string
	byMethod := map[string]int{}
	weakest := High
	for _, p := range ps {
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
	return fmt.Sprintf("%d logs placed (%s), weakest confidence %s", len(ps), strings.Join(parts, ", "), weakest)
}

// rank orders the confidence levels, weakest first.
func rank(confidence string) int {
	return slices.Index([]string{Low, Medium, High}, confidence)
}
