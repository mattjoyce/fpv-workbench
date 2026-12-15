package propose

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/anam"
)

// advancingRecord makes a later read return a different W, so a header cannot
// quietly take the watermark from a second read instead of its proposal's facts.
type advancingRecord struct {
	Record
	next uint64
}

func (r *advancingRecord) Facets(ctx context.Context, types ...string) (anam.Facets, error) {
	facets, err := r.Record.Facets(ctx, types...)
	facets.W = r.next
	r.next++
	return facets, err
}

func TestHeadersNameExactlyTheSnapshotUsedToBuildEachProposal(t *testing.T) {
	t.Parallel()
	for _, w := range []uint64{0, 987, 1<<53 + 1} {
		t.Run(fmt.Sprint(w), func(t *testing.T) {
			t.Parallel()
			a := newRig(t)
			a.in.Record = &advancingRecord{Record: a.record, next: w}
			analysis := a.mustPropose()
			if a.record.reads != 1 || analysis.Report.Anam == nil || analysis.Report.Anam.W != w ||
				!strings.Contains(string(analysis.Bytes), fmt.Sprintf("// watermark: %d\n", w)) {
				t.Fatalf("analysis read %d times, report %+v, header\n%s", a.record.reads, analysis.Report.Anam, analysis.Bytes)
			}

			r := newRecRig(t)
			r.in.Record = &advancingRecord{Record: r.record, next: w}
			records, report := r.must()
			if r.record.reads != 1 || report.Records.W != w ||
				!strings.Contains(string(records.bytes), fmt.Sprintf("// watermark: %d\n", w)) {
				t.Fatalf("records read %d times, report W %d, header\n%s", r.record.reads, report.Records.W, records.bytes)
			}
		})
	}
}
