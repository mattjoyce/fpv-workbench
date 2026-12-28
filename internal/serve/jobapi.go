package serve

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/remote"
)

const (
	defaultMaxConcurrentJobs = 4
	defaultMaxJobHistory     = 64
	defaultJobCancelGrace    = 5 * time.Second
	maxJobRequestBytes       = 64 << 10
	maxJobStdoutBytes        = 16 << 20
	maxJobLogBytes           = 4 << 20
	truncationMarker         = "\n... (output truncated)\n"
)

// limitedBuffer is a concurrency-safe byte buffer capped at limit bytes. Once
// full, it appends one truncation marker and discards further writes so log
// byte offsets remain strictly monotonic for polling clients.
type limitedBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func newLimitedBuffer(limit int) *limitedBuffer {
	return &limitedBuffer{limit: limit}
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.truncated {
		return len(p), nil
	}
	rem := b.limit - b.buf.Len()
	if len(p) <= rem {
		_, _ = b.buf.Write(p)
		return len(p), nil
	}
	if rem > 0 {
		_, _ = b.buf.Write(p[:rem])
	}
	_, _ = b.buf.WriteString(truncationMarker)
	b.truncated = true
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *limitedBuffer) truncatedOutput() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.truncated
}

type managedJob struct {
	mu              sync.Mutex
	id              string
	req             remote.Request
	startedAt       time.Time
	finishedAt      time.Time
	state           remote.State
	exitCode        *int
	errMsg          string
	report          json.RawMessage
	stdout          *limitedBuffer
	stderr          *limitedBuffer
	pid             int
	cancelRequested bool
	cancelOnce      sync.Once
	done            chan struct{}
}

func (j *managedJob) snapshot() remote.Job {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := remote.Job{
		Schema:    remote.JobSchema,
		ID:        j.id,
		Command:   j.req.Command,
		Session:   j.req.Session,
		Args:      append([]string(nil), j.req.Args...),
		State:     j.state,
		StartedAt: j.startedAt.UTC().Format(time.RFC3339Nano),
		Log:       j.stderr.String(),
		Error:     j.errMsg,
	}
	if !j.finishedAt.IsZero() {
		out.FinishedAt = j.finishedAt.UTC().Format(time.RFC3339Nano)
	}
	if j.exitCode != nil {
		code := *j.exitCode
		out.ExitCode = &code
	}
	if j.state != remote.StateRunning {
		out.Stdout = j.stdout.String()
		if len(j.report) > 0 {
			out.Report = append(json.RawMessage(nil), j.report...)
		}
	}
	return out
}

func (j *managedJob) summary() remote.Summary {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := remote.Summary{
		ID:        j.id,
		Command:   j.req.Command,
		Session:   j.req.Session,
		Args:      append([]string(nil), j.req.Args...),
		State:     j.state,
		StartedAt: j.startedAt.UTC().Format(time.RFC3339Nano),
		Error:     j.errMsg,
	}
	if !j.finishedAt.IsZero() {
		out.FinishedAt = j.finishedAt.UTC().Format(time.RFC3339Nano)
	}
	if j.exitCode != nil {
		code := *j.exitCode
		out.ExitCode = &code
	}
	return out
}

func (j *managedJob) requestCancel(grace time.Duration) {
	j.cancelOnce.Do(func() {
		j.mu.Lock()
		j.cancelRequested = true
		pid := j.pid
		running := j.state == remote.StateRunning
		j.mu.Unlock()
		if !running || pid <= 0 {
			return
		}
		_ = signalJobGroup(pid, syscall.SIGTERM)
		go func() {
			timer := time.NewTimer(grace)
			defer timer.Stop()
			select {
			case <-j.done:
			case <-timer.C:
				_ = signalJobGroup(pid, syscall.SIGKILL)
			}
		}()
	})
}

type jobManager struct {
	tokenFile     string
	configPath    string
	executable    string
	log           *slog.Logger
	maxConcurrent int
	maxHistory    int
	cancelGrace   time.Duration

	mu     sync.Mutex
	closed bool
	jobs   map[string]*managedJob
	order  []string
}

func newJobManager(tokenFile, configPath, executable string, log *slog.Logger) *jobManager {
	if log == nil {
		log = slog.Default()
	}
	return &jobManager{
		tokenFile:     tokenFile,
		configPath:    configPath,
		executable:    executable,
		log:           log,
		maxConcurrent: defaultMaxConcurrentJobs,
		maxHistory:    defaultMaxJobHistory,
		cancelGrace:   defaultJobCancelGrace,
		jobs:          make(map[string]*managedJob),
	}
}

func newJobID() (string, error) {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return "job_" + hex.EncodeToString(raw[:]), nil
}

func validServerJobID(id string) bool {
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

func (m *jobManager) start(req remote.Request) (remote.Job, error) {
	canon, argv, err := remote.BuildArgv(req, m.configPath)
	if err != nil {
		return remote.Job{}, problem(http.StatusBadRequest, err.Error())
	}
	exe, err := m.resolveExecutable()
	if err != nil {
		return remote.Job{}, problem(http.StatusInternalServerError, "cannot locate workbench executable")
	}
	id, err := newJobID()
	if err != nil {
		return remote.Job{}, problem(http.StatusInternalServerError, "cannot generate job id")
	}

	m.mu.Lock()
	if err := m.checkCapacityLocked(); err != nil {
		m.mu.Unlock()
		return remote.Job{}, err
	}
	mj := &managedJob{
		id:        id,
		req:       canon,
		startedAt: time.Now().UTC(),
		state:     remote.StateRunning,
		stdout:    newLimitedBuffer(maxJobStdoutBytes),
		stderr:    newLimitedBuffer(maxJobLogBytes),
		done:      make(chan struct{}),
	}
	cmd := exec.Command(exe, argv...) //nolint:gosec // Executable is this binary (or test override); argv is allow-listed by remote.BuildArgv.
	cmd.Stdout = mj.stdout
	cmd.Stderr = mj.stderr
	cmd.Env = os.Environ()
	setJobProcAttr(cmd)
	if err := cmd.Start(); err != nil {
		m.mu.Unlock()
		m.log.Error("remote job start failed", "command", canon.Command, "error", err)
		return remote.Job{}, problem(http.StatusInternalServerError, "failed to start job process")
	}
	mj.pid = cmd.Process.Pid
	m.jobs[id] = mj
	m.order = append(m.order, id)
	m.mu.Unlock()

	m.log.Info("remote job started", "id", id, "command", canon.Command, "session", canon.Session)
	go m.wait(mj, cmd)
	return mj.snapshot(), nil
}

func (m *jobManager) resolveExecutable() (string, error) {
	if m.executable != "" {
		return m.executable, nil
	}
	return os.Executable()
}

func (m *jobManager) checkCapacityLocked() error {
	if m.closed {
		return problem(http.StatusServiceUnavailable, "server is shutting down")
	}
	running := 0
	for _, existing := range m.jobs {
		existing.mu.Lock()
		if existing.state == remote.StateRunning {
			running++
		}
		existing.mu.Unlock()
	}
	if running >= m.maxConcurrent {
		return problem(http.StatusTooManyRequests, "too many running jobs")
	}
	return nil
}

func (m *jobManager) wait(mj *managedJob, cmd *exec.Cmd) {
	err := cmd.Wait()
	finishedAt := time.Now().UTC()
	code := waitExitCode(err)

	var report json.RawMessage
	if !mj.stdout.truncatedOutput() {
		trimmed := bytes.TrimSpace([]byte(mj.stdout.String()))
		if len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[') && json.Valid(trimmed) {
			report = trimmed
		}
	}

	mj.mu.Lock()
	mj.finishedAt = finishedAt
	mj.exitCode = &code
	mj.report = report
	switch {
	case mj.cancelRequested:
		mj.state = remote.StateCanceled
		mj.errMsg = "canceled"
	case err == nil:
		mj.state = remote.StateSucceeded
	default:
		mj.state = remote.StateFailed
	}
	state := mj.state
	mj.mu.Unlock()

	close(mj.done)
	m.log.Info("remote job finished", "id", mj.id, "command", mj.req.Command, "state", state, "exit_code", code)
	m.pruneHistory()
}

func (m *jobManager) pruneHistory() {
	m.mu.Lock()
	defer m.mu.Unlock()
	finished := 0
	for _, id := range m.order {
		j := m.jobs[id]
		if j == nil {
			continue
		}
		j.mu.Lock()
		isDone := j.state != remote.StateRunning
		j.mu.Unlock()
		if isDone {
			finished++
		}
	}
	if finished <= m.maxHistory {
		return
	}
	drop := finished - m.maxHistory
	kept := m.order[:0]
	for _, id := range m.order {
		j := m.jobs[id]
		if j == nil {
			continue
		}
		j.mu.Lock()
		isDone := j.state != remote.StateRunning
		j.mu.Unlock()
		if isDone && drop > 0 {
			delete(m.jobs, id)
			drop--
			continue
		}
		kept = append(kept, id)
	}
	m.order = kept
}

func (m *jobManager) get(id string) (remote.Job, bool) {
	m.mu.Lock()
	j := m.jobs[id]
	m.mu.Unlock()
	if j == nil {
		return remote.Job{}, false
	}
	return j.snapshot(), true
}

func (m *jobManager) list() remote.List {
	m.mu.Lock()
	ids := append([]string(nil), m.order...)
	byID := make([]*managedJob, 0, len(ids))
	for i := len(ids) - 1; i >= 0; i-- {
		if j := m.jobs[ids[i]]; j != nil {
			byID = append(byID, j)
		}
	}
	m.mu.Unlock()

	summaries := make([]remote.Summary, 0, len(byID))
	for _, j := range byID {
		summaries = append(summaries, j.summary())
	}
	return remote.List{Schema: remote.JobsListSchema, Jobs: summaries}
}

func (m *jobManager) cancel(ctx context.Context, id string) (remote.Job, bool) {
	m.mu.Lock()
	j := m.jobs[id]
	m.mu.Unlock()
	if j == nil {
		return remote.Job{}, false
	}
	j.requestCancel(m.cancelGrace)
	timer := time.NewTimer(m.cancelGrace + 200*time.Millisecond)
	defer timer.Stop()
	select {
	case <-j.done:
	case <-ctx.Done():
	case <-timer.C:
	}
	return j.snapshot(), true
}

// Close stops all running jobs and waits for their process groups to exit.
func (m *jobManager) Close() {
	m.mu.Lock()
	m.closed = true
	running := make([]*managedJob, 0, len(m.jobs))
	for _, j := range m.jobs {
		running = append(running, j)
	}
	m.mu.Unlock()

	for _, j := range running {
		j.requestCancel(m.cancelGrace)
	}
	deadline := time.NewTimer(m.cancelGrace + time.Second)
	defer deadline.Stop()
	for _, j := range running {
		select {
		case <-j.done:
		case <-deadline.C:
			return
		}
	}
}

func (s *server) authorizeJobs(w http.ResponseWriter, r *http.Request) error {
	if s.jobMgr == nil || strings.TrimSpace(s.jobMgr.tokenFile) == "" {
		return problem(http.StatusServiceUnavailable, "job API is disabled")
	}
	want, err := remote.ReadToken(s.jobMgr.tokenFile)
	if err != nil {
		s.log.Error("jobs token file unavailable", "error", err)
		return problem(http.StatusServiceUnavailable, "job API token is unavailable")
	}
	authz := r.Header.Get("Authorization")
	if len(authz) < 7 || !strings.EqualFold(authz[:7], "Bearer ") {
		w.Header().Set("WWW-Authenticate", `Bearer realm="fpv-workbench"`)
		return problem(http.StatusUnauthorized, "unauthorized")
	}
	got := strings.TrimSpace(authz[7:])
	if !remote.TokensEqual(got, want) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="fpv-workbench"`)
		return problem(http.StatusUnauthorized, "unauthorized")
	}
	return nil
}

func (s *server) jobsAPI(w http.ResponseWriter, r *http.Request) error {
	if err := s.authorizeJobs(w, r); err != nil {
		return err
	}
	if r.URL.Path == "/api/v2/jobs" {
		switch r.Method {
		case http.MethodGet, http.MethodHead:
			return sendJSON(w, r, http.StatusOK, s.jobMgr.list())
		case http.MethodPost:
			return s.startJob(w, r)
		default:
			w.Header().Set("Allow", "GET, HEAD, POST")
			return problem(http.StatusMethodNotAllowed, "method not allowed")
		}
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/v2/jobs/")
	if !validServerJobID(id) {
		return problem(http.StatusNotFound, "not found")
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		job, ok := s.jobMgr.get(id)
		if !ok {
			return problem(http.StatusNotFound, "job not found")
		}
		return sendJSON(w, r, http.StatusOK, job)
	case http.MethodDelete:
		job, ok := s.jobMgr.cancel(r.Context(), id)
		if !ok {
			return problem(http.StatusNotFound, "job not found")
		}
		return sendJSON(w, r, http.StatusOK, job)
	default:
		w.Header().Set("Allow", "GET, HEAD, DELETE")
		return problem(http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *server) startJob(w http.ResponseWriter, r *http.Request) error {
	body := http.MaxBytesReader(w, r.Body, maxJobRequestBytes)
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	var req remote.Request
	if err := dec.Decode(&req); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return problem(http.StatusRequestEntityTooLarge, "request body too large")
		}
		return problem(http.StatusBadRequest, "invalid JSON request body")
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return problem(http.StatusBadRequest, "unexpected trailing data in request body")
	}
	job, err := s.jobMgr.start(req)
	if err != nil {
		return err
	}
	w.Header().Set("Location", "/api/v2/jobs/"+job.ID)
	return sendJSON(w, r, http.StatusAccepted, job)
}
