package clean

import (
	"fmt"
	"strconv"
	"strings"
)

func parseGyroSpecs(specs []string) (gyroTimeline, error) {
	var gt gyroTimeline
	for _, spec := range specs {
		idx := strings.LastIndex(spec, ":")
		if idx <= 0 {
			return gyroTimeline{}, fmt.Errorf("invalid -bbl %q (expected path:clipOffsetSeconds)", spec)
		}
		p := spec[:idx]
		off, err := strconv.ParseFloat(spec[idx+1:], 64)
		if err != nil {
			return gyroTimeline{}, fmt.Errorf("invalid -bbl offset in %q: %w", spec, err)
		}
		if !finite(off) {
			return gyroTimeline{}, fmt.Errorf("non-finite -bbl offset")
		}
		sp, err := loadGyroSpan(p, off)
		if err != nil {
			return gyroTimeline{}, fmt.Errorf("load bbl %s: %w", p, err)
		}
		gt.Spans = append(gt.Spans, sp)
	}
	return gt, nil
}
