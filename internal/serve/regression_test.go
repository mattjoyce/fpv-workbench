package serve

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	"github.com/mattjoyce/fpv-workbench/internal/resolver"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

func TestMotorMeanUsesCompensatedSum(t *testing.T) {
	t.Parallel()
	var rows []string
	for i := range 5 {
		rows = append(rows, bbRow(1000000+i*1000, "4", "2", 2048))
	}
	log := parseBB(t, rows...)
	// All four motors agree in each row. Three small readings must survive
	// cancellation between large readings before the mean is rounded.
	for i := range log.Columns {
		if strings.HasPrefix(log.Columns[i].Name, "motor_") {
			log.Columns[i].Type = traces.I64
			log.Columns[i].Data = []int64{10000000000000000, 1, 1, 1, -10000000000000000}
		}
	}
	if got := floats(t, thin(t, log), "mot"); !slices.Equal(got, []float64{1}) {
		t.Fatalf("motor mean = %v, want [1]", got)
	}
}

func TestMakingChecksCacheBeforeEveryQueueCall(t *testing.T) {
	t.Parallel()
	rig := newMissRig(t, "invented clip bytes", "", false)
	if w := rig.get(""); w.Code != 200 {
		t.Fatalf("first request: %d %s", w.Code, w.Body.String())
	}
	v := rig.srv.views.value.Load()
	f := v.Snap.facts[typeRecording][0]
	key, err := remuxKey(f, v.Tools)
	if err != nil {
		t.Fatal(err)
	}
	// A later maker must read the cached result even if it already passed
	// the handler's cache check before another request published the clip.
	if err := rig.srv.make(context.Background(), f, key, v.Tools.FFmpeg); err != nil {
		t.Fatal(err)
	}
	if n := rig.queue.calls.Load(); n != 1 {
		t.Fatalf("cached making reached the queue: %d calls, want 1", n)
	}
}

func TestMakingDeadlineReturnsServiceUnavailable(t *testing.T) {
	t.Parallel()
	rig := newMissRig(t, "invented clip bytes", "", true)
	t.Cleanup(func() { _ = os.WriteFile(rig.gate, nil, 0o600) })
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		rig.srv.handler().ServeHTTP(w, httptest.NewRequest("GET", "/video/cccccccccccc", nil).WithContext(ctx))
		close(done)
	}()
	rig.waitFor(t, rig.started)
	select {
	case <-done:
		if w.Code != 503 {
			t.Fatalf("making deadline: %d %s, want 503", w.Code, w.Body.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("making deadline did not end the request")
	}
}

// memoryListener runs the real HTTP server over net.Pipe and can also inject
// an Accept failure without needing permission to bind a loopback port.
type memoryListener struct {
	connections chan net.Conn
	closed      chan struct{}
	once        sync.Once
	acceptErr   error
}

func newMemoryListener() *memoryListener {
	return &memoryListener{connections: make(chan net.Conn, 1), closed: make(chan struct{})}
}
func (l *memoryListener) Accept() (net.Conn, error) {
	if l.acceptErr != nil {
		return nil, l.acceptErr
	}
	select {
	case conn := <-l.connections:
		return conn, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}
func (l *memoryListener) Close() error { l.once.Do(func() { close(l.closed) }); return nil }
func (*memoryListener) Addr() net.Addr { return &net.UnixAddr{Name: "memory", Net: "unix"} }

func TestHTTPLifecycleErrorsWrapCauses(t *testing.T) {
	t.Parallel()
	t.Run("serve", func(t *testing.T) {
		t.Parallel()
		cause := errors.New("accept failed")
		ln := newMemoryListener()
		ln.acceptErr = cause
		err := runHTTP(context.Background(), ln, http.NotFoundHandler(), time.Second, slog.New(slog.DiscardHandler))
		if !errors.Is(err, ErrListen) || !errors.Is(err, cause) {
			t.Fatalf("Serve error lost its causes: %v", err)
		}
	})
	// A stop with requests still open is a normal stop: a request waiting on
	// its context ends at once, and one that ignores it is closed after grace.
	for _, tc := range []struct {
		name  string
		grace time.Duration
		wait  func(*http.Request, <-chan struct{})
	}{
		{"waiting request", 10 * time.Second, func(r *http.Request, _ <-chan struct{}) { <-r.Context().Done() }},
		{"request ignoring its context", 20 * time.Millisecond, func(_ *http.Request, release <-chan struct{}) { <-release }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ln := newMemoryListener()
			client, conn := net.Pipe()
			defer func() { _ = client.Close() }()
			ln.connections <- conn
			started, release := make(chan struct{}), make(chan struct{})
			defer close(release)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				done <- runHTTP(ctx, ln, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { close(started); tc.wait(r, release) }), tc.grace, slog.New(slog.DiscardHandler))
			}()
			go func() {
				_, _ = io.WriteString(client, "GET / HTTP/1.1\r\nHost: memory\r\n\r\n")
				_, _ = io.Copy(io.Discard, client)
			}()
			select {
			case <-started:
			case <-time.After(time.Second):
				t.Fatal("HTTP handler never started")
			}
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("normal stop with a request open: %v", err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("stop did not return")
			}
		})
	}
}

func TestHasCSVRequiresOutputDigest(t *testing.T) {
	t.Parallel()
	rig := newMissRig(t, "invented clip bytes", "", false)
	tools := Tools{Decoder: Tool{Version: "invented-decoder"}}
	f := fixture(t).facts[typeBlackbox][0]
	key, err := telemetryKey(f, typeBlackbox, tools)
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := rig.queue.Do(context.Background(), jobs.Job{Key: key, Run: func(_ context.Context, out *os.File) error { _, err := out.WriteString("invented traces"); return err }}, false)
	if err != nil || manifest.Result != "ok" {
		t.Fatalf("publish: %+v %v", manifest, err)
	}
	if has, err := rig.srv.hasCSV(f, tools); err != nil || !has {
		t.Fatalf("valid digest: %v %v", has, err)
	}
	manifest.OutputSHA256 = ""
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := key.Path()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rig.cache, entry, "manifest.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if has, err := rig.srv.hasCSV(f, tools); err != nil || has {
		t.Fatalf("missing digest: has_csv = %v, err = %v", has, err)
	}
}

func TestFlightWaiterHonorsOwnCancellation(t *testing.T) {
	t.Parallel()
	var making flights
	key := resolver.Key{Source: strings.Repeat("a", 64), Job: "clip-remux", Version: "1"}
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	first := make(chan error, 1)
	go func() {
		first <- making.do(context.Background(), key, func() error { close(started); <-release; return nil })
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("making never started")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	waiter := make(chan error, 1)
	go func() {
		waiter <- making.do(ctx, key, func() error { return errors.New("waiter started a second job") })
	}()
	cancel()
	select {
	case err := <-waiter:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("waiter returned %v, want its context error", err)
		}
	case <-time.After(time.Second):
		t.Fatal("waiter ignored its own cancellation")
	}
	select {
	case err := <-first:
		t.Fatalf("waiter ended the original job: %v", err)
	default:
	}
	unblock()
	select {
	case err := <-first:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("original job did not complete")
	}
}
