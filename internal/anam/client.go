// Package anam reads Anam's /v1 API: health, status, definitions and the timeline.
//
// It is the live adapter behind session.Reader. It uses only the standard
// library, never follows a redirect and never uses a proxy, since the daemon sits
// on the tailnet or the loopback. Every call has a timeout. The token is read from
// its file for each call, sent as a bearer token and never put in an error.
package anam

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const (
	// timeoutHeader is the daemon's own header for the caller's deadline. Both ends
	// spell it alike; the daemon answers before the caller gives up.
	timeoutHeader = "Anam-Timeout"
	// DefaultTimeout bounds one call when the caller names none.
	DefaultTimeout = 10 * time.Second
	// maxBody bounds what is read of one answer.
	maxBody = 32 << 20
	// maxToken bounds the token file, as Anam's own client does.
	maxToken = 4 << 10
	// healthBody is what /healthz answers when the ledger is readable.
	healthBody = "ready"
)

// Client reads one Anam daemon. It is safe for concurrent use.
type Client struct {
	base      string
	tokenFile string
	timeout   time.Duration
	margin    time.Duration // how much longer than timeout the client waits for the trip
	http      *http.Client
	minSpan   int64 // seconds; a window this narrow is not split further
}

// New returns a client for the daemon at baseURL. tokenFile is read for each
// authenticated call, so a missing token fails that call and not /healthz. A
// timeout of zero or less is DefaultTimeout.
func New(baseURL, tokenFile string, timeout time.Duration) (*Client, error) {
	u, err := url.Parse(baseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return nil, errors.New("invalid Anam URL")
	}
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	return &Client{
		base: strings.TrimSuffix(baseURL, "/"), tokenFile: tokenFile, timeout: timeout, margin: 2 * time.Second, minSpan: 1,
		http: &http.Client{
			// No proxy: Anam is on the tailnet or the loopback. No redirects: a
			// redirect would carry the token to another host.
			Transport:     &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: timeout}).DialContext},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

// Close drops idle connections.
func (c *Client) Close() { c.http.CloseIdleConnections() }

// readToken returns the token from its file. The error names the file by base
// name and never holds the token.
func (c *Client) readToken(op string) (string, error) {
	name := filepath.Base(c.tokenFile)
	bad := func(why string) error {
		return &Error{Kind: ErrTokenMissing, Op: op, Detail: "token file " + name + " " + why}
	}
	if c.tokenFile == "" {
		return "", &Error{Kind: ErrTokenMissing, Op: op, Detail: "no token file is configured"}
	}
	f, err := os.Open(c.tokenFile)
	if err != nil {
		return "", bad("is missing or unreadable")
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxToken+1))
	if closeErr := f.Close(); err != nil || closeErr != nil {
		return "", bad("is unreadable")
	}
	token := strings.TrimSpace(string(raw))
	switch {
	case len(raw) > maxToken:
		return "", bad("is too large")
	case token == "":
		return "", bad("is empty")
	case strings.ContainsAny(token, "\r\n"):
		return "", bad("is not a single line")
	}
	return token, nil
}

// Echoes reports whether s holds the reader token, or is a part of it at
// least eight bytes long, so that a caller can refuse to print a value an
// answer may have copied from the request. It reads the token file for the
// check and never returns the token. A token that cannot be read counts as
// echoed, so a caller that cannot check prints nothing.
func (c *Client) Echoes(s string) bool {
	token, err := c.readToken("token check")
	if err != nil {
		return true
	}
	return strings.Contains(s, token) || len(s) >= 8 && strings.Contains(token, s)
}

type response struct {
	status int
	body   []byte
}

// fetch makes one GET under its own deadline. A 2xx answer and a 413 come back as
// a response. A redirect, a token refusal, a daemon that cannot answer and any
// other status come back as a typed error. op names the call in an error, as a
// fixed route such as "GET /v1/receipts/{hash}", so a path that holds a value
// from an earlier answer is never quoted.
func (c *Client) fetch(ctx context.Context, op, path string, q url.Values, auth bool) (response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, http.NoBody)
	if err != nil {
		return response{}, unexpected(op, "cannot build the request")
	}
	if len(q) > 0 {
		req.URL.RawQuery = q.Encode()
	}
	if auth {
		token, err := c.readToken(op)
		if err != nil {
			return response{}, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set(timeoutHeader, c.timeout.String())
	ctx, cancel := context.WithTimeout(ctx, c.timeout+c.margin)
	defer cancel()
	resp, err := c.http.Do(req.WithContext(ctx))
	if err != nil {
		return response{}, c.transportError(ctx, op, err, auth)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if closeErr := resp.Body.Close(); err != nil || closeErr != nil {
		if err == nil {
			err = closeErr
		}
		return response{}, c.transportError(ctx, op, err, auth)
	}
	if len(body) > maxBody {
		return response{}, unexpected(op, "answer is larger than %d MiB", maxBody>>20)
	}
	return classify(op, resp.StatusCode, body, auth)
}

// transportError says why a call got no answer. It drops the URL from a url.Error
// so a message names the cause and not the address with its query. On a call
// that carried the token, the cause's text is never kept: net/http quotes what
// the server sent, a malformed Location header for one, and the server may
// have echoed the token there. Such an error says only what kind of failure
// it was.
func (c *Client) transportError(ctx context.Context, op string, err error, auth bool) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return &Error{Kind: ErrNotAnswering, Op: op, Detail: "no answer within " + (c.timeout + c.margin).String(), Err: context.DeadlineExceeded}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var ue *url.Error
	cause := err
	if errors.As(err, &ue) {
		cause = ue.Err
	}
	if auth {
		return transportClass(op, cause)
	}
	return &Error{Kind: ErrNotAnswering, Op: op, Detail: cause.Error(), Err: cause}
}

// transportClass names a failed authenticated call by its kind alone, in fixed
// text. Only a cause that holds no text from the server, a system error
// number, is kept for errors.Is.
func transportClass(op string, cause error) error {
	var errno syscall.Errno
	var netErr net.Error
	var dnsErr *net.DNSError
	switch {
	case strings.Contains(strings.ToLower(cause.Error()), "location"):
		return &Error{Kind: ErrUnexpected, Op: op, Detail: "unexpected redirect"}
	case errors.As(cause, &errno) && errno == syscall.ECONNREFUSED:
		return &Error{Kind: ErrNotAnswering, Op: op, Detail: "connection refused", Err: errno}
	case errors.As(cause, &netErr) && netErr.Timeout():
		return &Error{Kind: ErrNotAnswering, Op: op, Detail: "timed out"}
	case errors.As(cause, &dnsErr):
		return &Error{Kind: ErrNotAnswering, Op: op, Detail: "host not found"}
	}
	return &Error{Kind: ErrNotAnswering, Op: op, Detail: "the connection failed"}
}

// classify turns an answer into a response or a typed error. An error never
// quotes the body of an answer to a call that carried the token: a proxy or a
// diagnostic handler in front of Anam may echo the request, Authorization
// header and all, and the error reaches doctor's and status's reports. Such an
// error keeps the operation, the HTTP status and Anam's own error code, when
// it is one Anam names. An answer to /healthz, which carries no token, keeps a
// short form of its text.
//
// A success is returned before anything reads the body for an error, so a
// large page is not scanned for nothing.
func classify(op string, status int, body []byte, auth bool) (response, error) {
	if status >= 200 && status < 300 || status == http.StatusRequestEntityTooLarge {
		return response{status, body}, nil
	}
	f := failure(body)
	detail := f.Error
	if auth {
		detail = ""
	}
	switch {
	case status == http.StatusUnauthorized, status == http.StatusForbidden:
		return response{}, &Error{Kind: ErrTokenRefused, Op: op, Status: status}
	case status == http.StatusBadGateway, status == http.StatusServiceUnavailable, status == http.StatusGatewayTimeout:
		return response{}, &Error{Kind: ErrNotAnswering, Op: op, Status: status, Code: f.Code, Detail: detail}
	case status >= 300 && status < 400:
		return response{}, &Error{Kind: ErrUnexpected, Op: op, Status: status, Detail: "redirect refused"}
	}
	return response{}, &Error{Kind: ErrUnexpected, Op: op, Status: status, Code: f.Code, Detail: detail}
}

// apiError is the body of every non-success answer.
type apiError struct {
	Error    string `json:"error"`
	Code     string `json:"code"`
	TooLarge *struct {
		Matched  int    `json:"matched"`
		Bytes    int    `json:"bytes"`
		MaxBytes int    `json:"max_bytes"`
		FacetID  string `json:"facet_id"`
	} `json:"too_large"`
}

// knownCodes are the error codes Anam's /v1 names (anam internal/api/api.go).
// Any other code is text the answer chose, and is dropped.
var knownCodes = map[string]bool{"result_too_large": true, "cursor_invalid": true}

// failure decodes an error body, best effort. A body that is not Anam's error
// shape is reported as short plain text. A code Anam does not name is dropped.
func failure(body []byte) apiError {
	var e apiError
	if json.Unmarshal(body, &e) != nil || e.Error == "" {
		e = apiError{Error: shorten(string(body))}
	}
	e.Error = shorten(e.Error)
	if !knownCodes[e.Code] {
		e.Code = ""
	}
	return e
}

func shorten(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 200 {
		s = s[:200] + "..."
	}
	return s
}

// decode reads a success body into out. A body that is not JSON of the expected
// shape is an unexpected response.
func decode(op string, r response, out any) error {
	if err := json.Unmarshal(r.body, out); err != nil {
		return unexpected(op, "the body is not the expected JSON")
	}
	return nil
}

// Health asks /healthz, which needs no token. It returns nil when Anam can read
// its ledger.
func (c *Client) Health(ctx context.Context) error {
	r, err := c.fetch(ctx, "GET /healthz", "/healthz", nil, false)
	if err != nil {
		return err
	}
	if r.status != http.StatusOK || strings.TrimSpace(string(r.body)) != healthBody {
		return unexpected("GET /healthz", "the answer is not the Anam ready response")
	}
	return nil
}

// SourceStatus is what the daemon has seen of one importer's source.
type SourceStatus struct {
	Source          string `json:"source"`
	LastScanAt      string `json:"last_scan_at"`
	LastAdmissionAt string `json:"last_admission_at"`
}

// Status is the answer of /v1/status. Added fields in the answer are ignored.
type Status struct {
	Version           string         `json:"version"`
	Subject           string         `json:"subject"`
	Person            string         `json:"person"` // the older name for Subject
	LedgerID          string         `json:"ledger_id"`
	W                 uint64         `json:"w"`
	Since             string         `json:"since"`
	Sources           []SourceStatus `json:"sources"`
	DefaultProjection string         `json:"default_projection"`
}

// Status reads /v1/status.
func (c *Client) Status(ctx context.Context) (Status, error) {
	const op = "GET /v1/status"
	r, err := c.fetch(ctx, op, "/v1/status", nil, true)
	if err != nil {
		return Status{}, err
	}
	var s Status
	if r.status != http.StatusOK {
		return Status{}, unexpected(op, "status %d", r.status)
	}
	if err := decode(op, r, &s); err != nil {
		return Status{}, err
	}
	return s, nil
}
