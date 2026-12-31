// Package ductileclient talks to a local or embedded Ductile gateway API for
// durable background job queuing and live SSE status updates.
package ductileclient

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// ErrUnavailable reports that the Ductile gateway cannot be reached.
var ErrUnavailable = errors.New("ductile queue unavailable")

// Healthz is the subset of Ductile's GET /healthz response used by Studio.
type Healthz struct {
	Status        string `json:"status"`
	UptimeSeconds int64  `json:"uptime_seconds"`
	QueueDepth    int    `json:"queue_depth"`
	PluginsLoaded int    `json:"plugins_loaded"`
	Version       string `json:"version,omitempty"`
	Posture       string `json:"posture,omitempty"`
}

// TriggerResponse is returned by POST /plugin/{plugin}/{command}.
type TriggerResponse struct {
	JobID   string `json:"job_id"`
	Status  string `json:"status"`
	Plugin  string `json:"plugin"`
	Command string `json:"command"`
}

// JobStatusResponse is returned by GET /job/{job_id}.
type JobStatusResponse struct {
	JobID       string          `json:"job_id"`
	Status      string          `json:"status"`
	Plugin      string          `json:"plugin"`
	Command     string          `json:"command"`
	Result      json.RawMessage `json:"result,omitempty"`
	StartedAt   *time.Time      `json:"started_at,omitempty"`
	CompletedAt *time.Time      `json:"completed_at,omitempty"`
}

// JobListResponse is returned by GET /jobs.
type JobListResponse struct {
	Jobs  []JobItem `json:"jobs"`
	Total int       `json:"total"`
}

// JobItem is one row in GET /jobs.
type JobItem struct {
	JobID       string     `json:"job_id"`
	Plugin      string     `json:"plugin"`
	Command     string     `json:"command"`
	Status      string     `json:"status"`
	CreatedAt   time.Time  `json:"created_at"`
	StartedAt   *time.Time `json:"started_at,omitempty"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
	Attempt     int        `json:"attempt"`
}

// JobLogListResponse is returned by GET /job-logs.
type JobLogListResponse struct {
	Logs  []JobLogItem `json:"logs"`
	Total int          `json:"total"`
}

// JobLogItem is one row in GET /job-logs.
type JobLogItem struct {
	JobID       string          `json:"job_id"`
	LogID       string          `json:"log_id"`
	Plugin      string          `json:"plugin"`
	Command     string          `json:"command"`
	Status      string          `json:"status"`
	Attempt     int             `json:"attempt"`
	SubmittedBy string          `json:"submitted_by"`
	CreatedAt   time.Time       `json:"created_at"`
	CompletedAt time.Time       `json:"completed_at"`
	LastError   *string         `json:"last_error,omitempty"`
	Stderr      *string         `json:"stderr,omitempty"`
	Result      json.RawMessage `json:"result,omitempty"`
}

// Client calls a Ductile HTTP gateway.
type Client struct {
	baseURL   string
	tokenFile string
	http      *http.Client
	stream    *http.Client
}

// New returns a Client targeting baseURL using the bearer token at tokenFile.
func New(baseURL, tokenFile string) *Client {
	return &Client{
		baseURL:   strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		tokenFile: strings.TrimSpace(tokenFile),
		http:      &http.Client{Timeout: 10 * time.Second},
		stream:    &http.Client{},
	}
}

// Configured reports whether a queue URL is set.
func (c *Client) Configured() bool {
	return c != nil && c.baseURL != ""
}

func (c *Client) readToken() (string, error) {
	if c.tokenFile == "" {
		return "", nil
	}
	b, err := os.ReadFile(c.tokenFile)
	if err != nil {
		return "", fmt.Errorf("%w: read queue token: %w", ErrUnavailable, err)
	}
	tok := strings.TrimSpace(string(b))
	if tok == "" {
		return "", fmt.Errorf("%w: empty queue token file", ErrUnavailable)
	}
	return tok, nil
}

func (c *Client) doJSON(ctx context.Context, method, path string, body any, authRequired bool, out any) error {
	if !c.Configured() {
		return fmt.Errorf("%w: queue_url not configured", ErrUnavailable)
	}
	var bodyReader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bodyReader)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if authRequired {
		tok, err := c.readToken()
		if err != nil {
			return err
		}
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var apiErr struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &apiErr) == nil && apiErr.Error != "" {
			return fmt.Errorf("ductile %s %s (%d): %s", method, path, resp.StatusCode, apiErr.Error)
		}
		return fmt.Errorf("ductile %s %s (%d): %s", method, path, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("decode ductile %s: %w", path, err)
		}
	}
	return nil
}

// Health calls GET /healthz (unauthenticated liveness probe).
func (c *Client) Health(ctx context.Context) (Healthz, error) {
	var h Healthz
	err := c.doJSON(ctx, http.MethodGet, "/healthz", nil, false, &h)
	return h, err
}

// Trigger enqueues a direct plugin command via POST /plugin/{plugin}/{command}.
func (c *Client) Trigger(ctx context.Context, plugin, command string, payload any) (TriggerResponse, error) {
	var tr TriggerResponse
	body := map[string]any{}
	if payload != nil {
		body["payload"] = payload
	}
	path := "/plugin/" + url.PathEscape(plugin) + "/" + url.PathEscape(command)
	err := c.doJSON(ctx, http.MethodPost, path, body, true, &tr)
	return tr, err
}

// ListJobs calls GET /jobs?limit=N.
func (c *Client) ListJobs(ctx context.Context, limit int) (JobListResponse, error) {
	limit = clampLimit(limit)
	var res JobListResponse
	err := c.doJSON(ctx, http.MethodGet, "/jobs?limit="+strconv.Itoa(limit), nil, true, &res)
	return res, err
}

// ListJobLogs calls GET /job-logs?limit=N.
func (c *Client) ListJobLogs(ctx context.Context, limit int) (JobLogListResponse, error) {
	limit = clampLimit(limit)
	var res JobLogListResponse
	err := c.doJSON(ctx, http.MethodGet, "/job-logs?limit="+strconv.Itoa(limit), nil, true, &res)
	return res, err
}

// GetJob calls GET /job/{jobID}.
func (c *Client) GetJob(ctx context.Context, jobID string) (JobStatusResponse, error) {
	var res JobStatusResponse
	err := c.doJSON(ctx, http.MethodGet, "/job/"+url.PathEscape(jobID), nil, true, &res)
	return res, err
}

func clampLimit(limit int) int {
	if limit <= 0 {
		return 50
	}
	if limit > 200 {
		return 200
	}
	return limit
}

// ProxyEvents opens Ductile's GET /events SSE stream and relays each line to w
// until ctx ends or the upstream stream closes.
func (c *Client) ProxyEvents(ctx context.Context, w http.ResponseWriter, lastEventID string) error {
	if !c.Configured() {
		return fmt.Errorf("%w: queue_url not configured", ErrUnavailable)
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		return errors.New("streaming unsupported")
	}
	tok, err := c.readToken()
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/events", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream")
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	if lastEventID != "" {
		req.Header.Set("Last-Event-ID", lastEventID)
	}
	resp, err := c.stream.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("ductile /events returned %d", resp.StatusCode)
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if _, err := fmt.Fprintf(w, "%s\n", line); err != nil {
			return nil
		}
		if line == "" {
			flusher.Flush()
		}
	}
	return nil
}
