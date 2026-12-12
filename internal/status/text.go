package status

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
)

// WriteText writes the short human form: the session and Anam, a count per
// column, one row per file, and each reason once with the files it applies to.
func (r Report) WriteText(w io.Writer) error {
	p := &printer{w: w}
	p.linef("session %s", r.Session)
	if r.Error != "" {
		p.linef("error: %s", r.Error)
		return p.err
	}
	switch {
	case r.Anam.W != nil:
		held := "does not hold"
		if r.Anam.Session != nil && *r.Anam.Session {
			held = "holds"
		}
		p.linef("anam: answering at W %d, %s %s", *r.Anam.W, held, r.AnamSession)
	default:
		p.linef("anam: unknown, %s", r.Anam.Reason)
	}
	p.linef("%d files", len(r.Files))
	for _, col := range []string{ColExtracted, ColAligned, ColProposed, ColAnam} {
		var parts []string
		for _, state := range sortedStates(r.Summary[col]) {
			parts = append(parts, fmt.Sprintf("%d %s", r.Summary[col][state], state))
		}
		p.linef("  %-10s %s", col+":", strings.Join(parts, ", "))
	}
	if len(r.Files) == 0 {
		return p.err
	}
	prefix := "flights/" + r.Session + "/evidence/"
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	p.w = tw
	p.linef("FILE\tKIND\tEXTRACTED\tALIGNED\tPROPOSED\tON ANAM")
	for _, f := range r.Files {
		p.linef("%s\t%s\t%s\t%s\t%s\t%s", strings.TrimPrefix(f.Path, prefix), f.Kind, f.Extracted.State, f.Aligned.State, f.Proposed.State, f.Anam.State)
	}
	if err := tw.Flush(); err != nil && p.err == nil {
		p.err = err
	}
	p.w = w
	for _, n := range notes(r.Files, prefix) {
		p.linef("%s", n)
	}
	return p.err
}

// printer keeps the first write error, so the text form reads straight down.
type printer struct {
	w   io.Writer
	err error
}

func (p *printer) linef(format string, args ...any) {
	if p.err == nil {
		_, p.err = fmt.Fprintf(p.w, format+"\n", args...)
	}
}

// notes lists each reason once, with the files it applies to. A reason shared by
// more than three files gives a count instead of the names.
func notes(files []File, prefix string) []string {
	type key struct{ col, state, reason string }
	var order []key
	byKey := map[key][]string{}
	for _, f := range files {
		for _, c := range []struct {
			col string
			m   Mark
		}{{ColExtracted, f.Extracted}, {ColAligned, f.Aligned}, {ColProposed, f.Proposed}, {ColAnam, f.Anam}} {
			if c.m.Reason == "" {
				continue
			}
			k := key{c.col, c.m.State, c.m.Reason}
			if _, seen := byKey[k]; !seen {
				order = append(order, k)
			}
			byKey[k] = append(byKey[k], strings.TrimPrefix(f.Path, prefix))
		}
	}
	out := make([]string, 0, len(order))
	for _, k := range order {
		names := byKey[k]
		which := strings.Join(names, ", ")
		if len(names) > 3 {
			which = fmt.Sprintf("%d files", len(names))
		}
		out = append(out, fmt.Sprintf("%s %s (%s): %s", k.col, k.state, which, k.reason))
	}
	slices.Sort(out)
	return out
}
