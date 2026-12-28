package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"
)

const (
	// DefaultTimeout bounds one HTTP request to the remote server.
	DefaultTimeout = 15 * time.Second
	// maxResponseBytes bounds one job API HTTP response (16 MiB stdout + 4 MiB log + JSON framing).
	maxResponseBytes = 24 << 20
	// defaultPollInitial is the initial interval while waiting for a remote job.
	defaultPollInitial = 100 * time.Millisecond
	// defaultPollMax is the steady-state poll interval for long-running jobs.
	defaultPollMax = time.Second
	// cancelTimeout bounds the DELETE call sent when the local caller interrupts.
	cancelTimeout = 5 * time.Second
)

var (
	// ErrTokenRefused means the remote server rejected the bearer token (401/403).
	ErrTokenRefused = errors.New("jobs token refused")
	// ErrUnavailable means the remote job API is disabled or unavailable (503/502/504).
	ErrUnavailable = errors.New("remote job API unavailable")
	// ErrTooManyJobs means the remote server hit its concurrent job cap (429).
	ErrTooManyJobs = errors.New("too many remote jobs running")
	// ErrNotAnswering means the remote server could not be reached or timed out.
	ErrNotAnswering = errors.New("remote workbench not answering")
	// ErrUnexpected means the remote server returned an unexpected status or body.
	ErrUnexpected = errors.New("unexpected response from remote workbench")
)

// Options tunes a Client. Zero values use safe defaults.
type Options struct {
	Timeout     time.Duration
	PollInitial time.Duration
	PollMax     time.Duration
}

// Client talks to a remote workbench serve instance's /api/v2/jobs API.
// It never uses a proxy and never follows redirects, so the bearer token is
// sent only to the configured origin.
type Client struct {
	base        string
	tokenFile   string
	timeout     time.Duration
	pollInitial time.Duration
	pollMax     time.Duration
	http        *http.Client
}

// New constructs a Client for baseURL authenticating with tokenFile.
func New(baseURL, tokenFile string, opts Options) (*Client, error) {
	u, err := url.Parse(baseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return nil, fmt.Errorf("%w: invalid remote URL", ErrInvalidRequest)
	}
	if u.Path != "" && u.Path != "/" || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("%w: remote URL must be scheme://host[:port] with no path or query", ErrInvalidRequest)
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	pollInit := opts.PollInitial
	if pollInit <= 0 {
		pollInit = defaultPollInitial
	}
	pollMax := opts.PollMax
	if pollMax <= 0 {
		pollMax = defaultPollMax
	}
	if pollMax < pollInit {
		pollMax = pollInit
	}
	return &Client{
		base:        strings.TrimSuffix(baseURL, "/"),
		tokenFile:   tokenFile,
		timeout:     timeout,
		pollInitial: pollInit,
		pollMax:     pollMax,
		http: &http.Client{
			Transport: &http.Transport{
				Proxy:       nil,
				DialContext: (&net.Dialer{Timeout: timeout}).DialContext,
			},
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

// Close releases idle HTTP connections.
func (c *Client) Close() { c.http.CloseIdleConnections() }

// Start submits a validated job request via POST /api/v2/jobs.
func (c *Client) Start(ctx context.Context, req Request) (Job, error) {
	canon, err := Validate(req)
	if err != nil {
		return Job{}, err
	}
	payload, err := json.Marshal(canon)
	if err != nil {
		return Job{}, fmt.Errorf("%w: marshal request: %w", ErrInvalidRequest, err)
	}
	body, status, err := c.do(ctx, http.MethodPost, "POST /api/v2/jobs", "/api/v2/jobs", payload)
	if err != nil {
		return Job{}, err
	}
	if status != http.StatusAccepted && status != http.StatusOK {
		return Job{}, fmt.Errorf("%w: POST /api/v2/jobs returned HTTP %d", ErrUnexpected, status)
	}
	var job Job
	if err := json.Unmarshal(body, &job); err != nil || job.ID == "" {
		return Job{}, fmt.Errorf("%w: POST /api/v2/jobs returned invalid job JSON", ErrUnexpected)
	}
	return job, nil
}

// Get fetches one job's status and output via GET /api/v2/jobs/{id}.
func (c *Client) Get(ctx context.Context, id string) (Job, error) {
	if !validJobID(id) {
		return Job{}, fmt.Errorf("%w: invalid job id", ErrInvalidRequest)
	}
	body, status, err := c.do(ctx, http.MethodGet, "GET /api/v2/jobs/{id}", "/api/v2/jobs/"+id, nil)
	if err != nil {
		return Job{}, err
	}
	if status != http.StatusOK {
		return Job{}, fmt.Errorf("%w: GET /api/v2/jobs/{id} returned HTTP %d", ErrUnexpected, status)
	}
	var job Job
	if err := json.Unmarshal(body, &job); err != nil || job.ID == "" {
		return Job{}, fmt.Errorf("%w: GET /api/v2/jobs/{id} returned invalid job JSON", ErrUnexpected)
	}
	return job, nil
}

// List fetches recent and running jobs via GET /api/v2/jobs.
func (c *Client) List(ctx context.Context) (List, error) {
	body, status, err := c.do(ctx, http.MethodGet, "GET /api/v2/jobs", "/api/v2/jobs", nil)
	if err != nil {
		return List{}, err
	}
	if status != http.StatusOK {
		return List{}, fmt.Errorf("%w: GET /api/v2/jobs returned HTTP %d", ErrUnexpected, status)
	}
	var out List
	if err := json.Unmarshal(body, &out); err != nil {
		return List{}, fmt.Errorf("%w: GET /api/v2/jobs returned invalid list JSON", ErrUnexpected)
	}
	return out, nil
}

// Cancel requests cancellation of a remote job via DELETE /api/v2/jobs/{id}.
func (c *Client) Cancel(ctx context.Context, id string) (Job, error) {
	if !validJobID(id) {
		return Job{}, fmt.Errorf("%w: invalid job id", ErrInvalidRequest)
	}
	body, status, err := c.do(ctx, http.MethodDelete, "DELETE /api/v2/jobs/{id}", "/api/v2/jobs/"+id, nil)
	if err != nil {
		return Job{}, err
	}
	if status != http.StatusOK {
		return Job{}, fmt.Errorf("%w: DELETE /api/v2/jobs/{id} returned HTTP %d", ErrUnexpected, status)
	}
	var job Job
	if err := json.Unmarshal(body, &job); err != nil || job.ID == "" {
		return Job{}, fmt.Errorf("%w: DELETE /api/v2/jobs/{id} returned invalid job JSON", ErrUnexpected)
	}
	return job, nil
}

// Run starts req on the remote workbench, streams its progress log to stderr
// while polling, cancels the remote job if ctx ends, writes its exact stdout to
// stdout, and returns the remote command's exit code.
func (c *Client) Run(ctx context.Context, req Request, stdout, stderr io.Writer) (int, error) {
	job, err := c.Start(ctx, req)
	if err != nil {
		return 0, err
	}
	jobID := job.ID
	logOffset := 0
	if err := flushLogDelta(stderr, job.Log, &logOffset); err != nil {
		return 0, err
	}

	wait := c.pollInitial
	for job.State == StateRunning {
		if err := sleepOrCancel(ctx, wait); err != nil {
			c.cancelBestEffort(ctx, jobID)
			return 0, err
		}
		job, err = c.Get(ctx, jobID)
		if err != nil {
			if ctx.Err() != nil {
				c.cancelBestEffort(ctx, jobID)
				return 0, ctx.Err()
			}
			return 0, err
		}
		if err := flushLogDelta(stderr, job.Log, &logOffset); err != nil {
			return 0, err
		}
		wait = min(wait*2, c.pollMax)
	}

	if err := flushLogDelta(stderr, job.Log, &logOffset); err != nil {
		return 0, err
	}
	if stdout != nil && job.Stdout != "" {
		if _, err := io.WriteString(stdout, job.Stdout); err != nil {
			return 0, err
		}
	}
	if job.State == StateCanceled {
		return 0, fmt.Errorf("%w: remote job %s was canceled", ErrNotAnswering, job.ID)
	}
	if job.ExitCode == nil {
		return 0, fmt.Errorf("%w: remote job %s finished without an exit code", ErrUnexpected, job.ID)
	}
	return *job.ExitCode, nil
}

func flushLogDelta(w io.Writer, logText string, offset *int) error {
	if len(logText) <= *offset {
		return nil
	}
	chunk := logText[*offset:]
	*offset = len(logText)
	if w == nil {
		return nil
	}
	_, err := io.WriteString(w, chunk)
	return err
}

func sleepOrCancel(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (c *Client) cancelBestEffort(ctx context.Context, id string) {
	cancelCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cancelTimeout)
	defer cancel()
	_, _ = c.Cancel(cancelCtx, id)
}

func validJobID(id string) bool {
	if len(id) < 8 || len(id) > 64 {
		return false
	}
	for _, r := range id {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_' && r != '-' {
			return false
		}
	}
	return true
}

func (c *Client) do(ctx context.Context, method, op, path string, payload []byte) ([]byte, int, error) {
	token, err := ReadToken(c.tokenFile)
	if err != nil {
		return nil, 0, err
	}
	var bodyReader io.Reader = http.NoBody
	if len(payload) > 0 {
		bodyReader = bytes.NewReader(payload)
	}
	reqCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, method, c.base+path, bodyReader)
	if err != nil {
		return nil, 0, fmt.Errorf("%w: %s: cannot build request", ErrUnexpected, op)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if len(payload) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, classifyTransport(ctx, reqCtx, op, err)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	closeErr := resp.Body.Close()
	if err != nil || closeErr != nil {
		if err == nil {
			err = closeErr
		}
		return nil, 0, classifyTransport(ctx, reqCtx, op, err)
	}
	if len(body) > maxResponseBytes {
		return nil, 0, fmt.Errorf("%w: %s: response exceeded %d MiB", ErrUnexpected, op, maxResponseBytes>>20)
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return body, resp.StatusCode, nil
	}
	// Never quote response body bytes in errors from authenticated calls, in
	// case an intermediary or misconfigured server echoed the Authorization header.
	switch resp.StatusCode {
	case http.StatusBadRequest:
		return nil, resp.StatusCode, fmt.Errorf("%w: %s rejected by remote server (HTTP 400)", ErrInvalidRequest, op)
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, resp.StatusCode, fmt.Errorf("%w: %s (HTTP %d)", ErrTokenRefused, op, resp.StatusCode)
	case http.StatusTooManyRequests:
		return nil, resp.StatusCode, fmt.Errorf("%w: %s (HTTP 429)", ErrTooManyJobs, op)
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return nil, resp.StatusCode, fmt.Errorf("%w: %s (HTTP %d)", ErrUnavailable, op, resp.StatusCode)
	default:
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			return nil, resp.StatusCode, fmt.Errorf("%w: %s redirect refused (HTTP %d)", ErrUnexpected, op, resp.StatusCode)
		}
		return nil, resp.StatusCode, fmt.Errorf("%w: %s returned HTTP %d", ErrUnexpected, op, resp.StatusCode)
	}
}

func classifyTransport(callerCtx, reqCtx context.Context, op string, err error) error {
	if callerCtx.Err() != nil {
		return callerCtx.Err()
	}
	if errors.Is(reqCtx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%w: %s timed out", ErrNotAnswering, op)
	}
	var ue *url.Error
	cause := err
	if errors.As(err, &ue) {
		cause = ue.Err
	}
	var errno syscall.Errno
	var netErr net.Error
	var dnsErr *net.DNSError
	switch {
	case strings.Contains(strings.ToLower(cause.Error()), "location"):
		return fmt.Errorf("%w: %s unexpected redirect", ErrUnexpected, op)
	case errors.As(cause, &errno) && errno == syscall.ECONNREFUSED:
		return fmt.Errorf("%w: %s connection refused", ErrNotAnswering, op)
	case errors.As(cause, &netErr) && netErr.Timeout():
		return fmt.Errorf("%w: %s timed out", ErrNotAnswering, op)
	case errors.As(cause, &dnsErr):
		return fmt.Errorf("%w: %s host not found", ErrNotAnswering, op)
	default:
		return fmt.Errorf("%w: %s connection failed", ErrNotAnswering, op)
	}
}
