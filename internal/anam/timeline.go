package anam

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"time"
)

// Entry is one live facet as /v1/timeline serves it. Payload is the JSON the
// source wrote, unchanged. Fields Anam adds later are ignored.
type Entry struct {
	FacetID        string          `json:"facet_id"`
	Type           string          `json:"type"`
	FactTime       string          `json:"fact_time"`
	Series         string          `json:"series"`
	Source         string          `json:"source"`
	SourceRef      string          `json:"source_ref"`
	Status         string          `json:"status"`
	Classification string          `json:"classification"`
	ContentHash    string          `json:"content_hash"`
	Payload        json.RawMessage `json:"payload"`
}

// Live reports whether the entry is a current fact. Anam's fold calls admitted
// and endorsed facets live; any other status word is not kept.
func (e Entry) Live() bool { return e.Status == "admitted" || e.Status == "endorsed" }

type page struct {
	Offset        int    `json:"offset"`
	ReturnedCount int    `json:"returned_count"`
	TotalCount    int    `json:"total_count"`
	NextCursor    string `json:"next_cursor"`
}

// answer is a timeline answer, or one page of a receipt. A token that records its
// reads gets receipt_hash and page beside the usual fields.
type answer struct {
	W           *int64          `json:"w"`
	Entries     []Entry         `json:"entries"`
	Frame       json.RawMessage `json:"frame"`
	ReceiptHash string          `json:"receipt_hash"`
	Hash        string          `json:"hash"`
	Page        *page           `json:"page"`
}

// window is a fact-time range, from inclusive and to exclusive. The zero value
// is no window.
type window struct{ from, to time.Time }

func (w window) bounded() bool { return !w.from.IsZero() }

// The widest window a split starts from. A fact outside it makes the split's
// count disagree with Anam's, which fails the read rather than lose it.
var (
	rootFrom = time.Date(1000, 1, 1, 0, 0, 0, 0, time.UTC)
	rootTo   = time.Date(3000, 1, 1, 0, 0, 0, 0, time.UTC)
)

// maxReads caps the requests of one snapshot, so a daemon that keeps answering 413
// cannot be asked forever.
const maxReads = 2000

// maxPages caps one cursor walk, as a second guard besides the page counts.
const maxPages = 10000

// read holds the state of one snapshot: the watermark the first answer fixed and
// the number of requests made. It lives for one ReadSnapshot call.
type read struct {
	c      *Client
	w      uint64
	pinned bool
	reads  int
}

// pin fixes W on the first answer and demands the same W from every later one.
func (r *read) pin(op string, w *int64) error {
	if w == nil || *w < 0 {
		return unexpected(op, "the answer has no usable watermark")
	}
	if !r.pinned {
		r.w, r.pinned = uint64(*w), true
		return nil
	}
	if uint64(*w) != r.w {
		return unexpected(op, "the answer is at W %d, the snapshot is at W %d", *w, r.w)
	}
	return nil
}

func (r *read) get(ctx context.Context, op, path string, q url.Values) (response, error) {
	if r.reads++; r.reads > maxReads {
		return response{}, &Error{Kind: ErrTooLarge, Op: op, Detail: "too many requests for one snapshot"}
	}
	return r.c.fetch(ctx, op, path, q, true)
}

// entries reads every live-or-not entry of one type in win at the snapshot's W.
// Anam answers 413 for a read over its bound, so the window is split in half and
// both halves are read, down to a minimum span. A window with no bounds is first
// cut to the widest window.
func (r *read) entries(ctx context.Context, typ string, win window) ([]Entry, error) {
	const op = "GET /v1/timeline"
	q := url.Values{"zone": {"UTC"}, "type": {typ}}
	if win.bounded() {
		q.Set("from", win.from.UTC().Format(time.RFC3339))
		q.Set("to", win.to.UTC().Format(time.RFC3339))
	}
	if r.pinned && r.w > 0 {
		q.Set("w", strconv.FormatUint(r.w, 10))
	}
	resp, err := r.get(ctx, op, "/v1/timeline", q)
	if err != nil {
		return nil, err
	}
	if resp.status == http.StatusRequestEntityTooLarge {
		return r.split(ctx, typ, win, failure(resp.body))
	}
	if resp.status != http.StatusOK {
		return nil, unexpected(op, "status %d", resp.status)
	}
	var a answer
	if err := decode(op, resp, &a); err != nil {
		return nil, err
	}
	if err := r.pin(op, a.W); err != nil {
		return nil, err
	}
	if len(a.Frame) > 0 && string(a.Frame) != "null" {
		return nil, unexpected(op, "the answer is a frame, which was not asked for")
	}
	return r.follow(ctx, a)
}

// split answers a 413. A single facet over the bound cannot be narrowed.
func (r *read) split(ctx context.Context, typ string, win window, f apiError) ([]Entry, error) {
	const op = "GET /v1/timeline"
	if f.TooLarge == nil || f.TooLarge.FacetID != "" || f.TooLarge.Matched <= 1 {
		return nil, &Error{Kind: ErrTooLarge, Op: op, Status: http.StatusRequestEntityTooLarge, Code: f.Code, Detail: "a read of " + typ + " is over the bound and cannot be narrowed"}
	}
	if !win.bounded() {
		win = window{rootFrom, rootTo}
	}
	span := win.to.Unix() - win.from.Unix()
	if span <= r.c.minSpan || span < 2 {
		return nil, &Error{Kind: ErrTooLarge, Op: op, Status: http.StatusRequestEntityTooLarge, Code: f.Code,
			Detail: strconv.FormatInt(span, 10) + " s of " + typ + " is still over the read bound"}
	}
	mid := time.Unix(win.from.Unix()+span/2, 0).UTC()
	first, err := r.entries(ctx, typ, window{win.from, mid})
	if err != nil {
		return nil, err
	}
	second, err := r.entries(ctx, typ, window{mid, win.to})
	if err != nil {
		return nil, err
	}
	if len(first)+len(second) != f.TooLarge.Matched {
		return nil, unexpected(op, "the halves of a %s window hold %d entries, Anam counted %d", typ, len(first)+len(second), f.TooLarge.Matched)
	}
	return append(first, second...), nil
}

// receiptHash is the shape of a receipt's hash in Anam's /v1 contract.
var receiptHash = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// follow returns the answer's entries, and when the answer is a page of a filed
// receipt, every later page, or an error. A list that cannot be proved whole is
// never returned.
func (r *read) follow(ctx context.Context, a answer) ([]Entry, error) {
	const op = "GET /v1/receipts/{hash}"
	if a.Page == nil {
		if a.ReceiptHash != "" {
			return nil, unexpected(op, "the answer is a receipt without a page")
		}
		return a.Entries, nil
	}
	got := a.Entries
	total, cursor := a.Page.TotalCount, a.Page.NextCursor
	if a.Page.Offset != 0 || a.Page.ReturnedCount != len(a.Entries) {
		return nil, unexpected(op, "the first page does not start at the first facet")
	}
	for pages := 0; cursor != ""; pages++ {
		if a.ReceiptHash == "" || pages >= maxPages || len(a.Entries) == 0 {
			return nil, unexpected(op, "the answer has a next page but no way to read it")
		}
		// The hash goes into the next request's path, so it must be one.
		if !receiptHash.MatchString(a.ReceiptHash) {
			return nil, unexpected(op, "the receipt hash is not sha256: and 64 hex digits")
		}
		next, err := r.nextPage(ctx, a.ReceiptHash, cursor, len(got))
		if err != nil {
			return nil, err
		}
		got = append(got, next.Entries...)
		a.Entries, cursor = next.Entries, next.Page.NextCursor
	}
	if len(got) != total {
		return nil, unexpected(op, "the pages hold %d entries, the receipt has %d", len(got), total)
	}
	return got, nil
}

// nextPage reads one page by cursor and checks that it is the one asked for.
func (r *read) nextPage(ctx context.Context, hash, cursor string, have int) (answer, error) {
	const op = "GET /v1/receipts/{hash}"
	resp, err := r.get(ctx, op, "/v1/receipts/"+url.PathEscape(hash), url.Values{"cursor": {cursor}})
	if err != nil {
		return answer{}, err
	}
	if resp.status != http.StatusOK {
		return answer{}, unexpected(op, "status %d", resp.status)
	}
	var next answer
	if err := decode(op, resp, &next); err != nil {
		return answer{}, err
	}
	if next.Page == nil || next.Hash != hash || next.Page.Offset != have || next.Page.ReturnedCount != len(next.Entries) || len(next.Frame) > 0 && string(next.Frame) != "null" {
		return answer{}, unexpected(op, "a page does not follow the one before it")
	}
	return next, nil
}
