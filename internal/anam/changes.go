package anam

import (
	"context"
	"net/http"
	"net/url"
)

// Change is a ledger event, ordered by sequence rather than fact time.
type Change struct {
	Seq             uint64 `json:"seq"`
	FacetID         string `json:"facet_id"`
	ArtifactVersion uint64 `json:"artifact_version"`
	Kind            string `json:"kind"`
}

// Changes reads complete event history through W, including reversions and
// transient facets. A later head is allowed, but callers filter at their W.
func (r *Reader) Changes(ctx context.Context, through uint64) ([]Change, error) {
	const op = "GET /v1/changes"
	resp, err := r.c.fetch(ctx, op, "/v1/changes", url.Values{"since": {"0001-01-01T00:00:00Z"}, "zone": {"UTC"}}, true)
	if err != nil {
		return nil, err
	}
	if resp.status != http.StatusOK {
		return nil, unexpected(op, "status %d", resp.status)
	}
	var data struct {
		W       *uint64   `json:"w"`
		Index   *uint64   `json:"index_seq"`
		Changes *[]Change `json:"changes"`
	}
	if err := decode(op, resp, &data); err != nil {
		return nil, err
	}
	if data.W == nil || *data.W < through || data.Index == nil || *data.Index < *data.W || data.Changes == nil {
		return nil, unexpected(op, "incomplete history through the snapshot watermark")
	}
	seen := map[uint64]bool{}
	for _, c := range *data.Changes {
		if c.Seq == 0 || c.Seq > *data.W || seen[c.Seq] || c.FacetID == "" || c.ArtifactVersion == 0 || (c.Kind != "admitted" && c.Kind != "superseded" && c.Kind != "tombstoned") {
			return nil, unexpected(op, "invalid change event")
		}
		seen[c.Seq] = true
	}
	return *data.Changes, nil
}
