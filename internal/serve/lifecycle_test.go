package serve

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/config"
)

func TestHTTPShutsDownOnCancellation(t *testing.T) {
	t.Parallel()
	ln := newMemoryListener()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- runHTTP(ctx, ln, http.NotFoundHandler(), time.Second) }()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("shutdown stalled")
	}
}

func TestHTTPServerClosedIsNormalStop(t *testing.T) {
	t.Parallel()
	ln := newMemoryListener()
	ln.acceptErr = http.ErrServerClosed
	if err := runHTTP(context.Background(), ln, http.NotFoundHandler(), time.Second); err != nil {
		t.Fatalf("normal Serve completion: %v", err)
	}
}

func TestHTTPStopsCleanlyWithActiveClient(t *testing.T) {
	t.Parallel()
	ln := newMemoryListener()
	client, conn := net.Pipe()
	defer func() { _ = client.Close() }()
	ln.connections <- conn
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- runHTTP(ctx, ln, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			close(started)
			<-release
			w.WriteHeader(http.StatusNoContent)
		}), time.Second)
	}()
	response := make(chan error, 1)
	go func() {
		_, err := io.WriteString(client, "GET / HTTP/1.1\r\nHost: memory\r\n\r\n")
		if err == nil {
			_, err = io.Copy(io.Discard, client)
		}
		response <- err
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("request did not start")
	}
	cancel()
	unblock()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("clean HTTP stop: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("clean shutdown stalled")
	}
	select {
	case err := <-response:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("client did not finish")
	}
}

func TestShutdownTimeoutIsNotAUsageError(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("loopback unavailable: %v", err)
	}
	started, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	h := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		close(started)
		<-release
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- runHTTP(ctx, ln, h, 50*time.Millisecond) }()
	go func() {
		resp, err := http.Get("http://" + ln.Addr().String() + "/")
		if err == nil {
			_ = resp.Body.Close()
		}
	}()
	<-started
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, ErrShutdown) {
			t.Fatalf("got %v, want ErrShutdown", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown stalled")
	}
}

func TestListenFailureIsNamed(t *testing.T) {
	t.Parallel()
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("loopback unavailable: %v", err)
	}
	defer func() { _ = taken.Close() }()
	err = Run(context.Background(), config.Config{ListenAddress: taken.Addr().String()}, Options{})
	if !errors.Is(err, ErrListen) {
		t.Fatalf("got %v, want ErrListen", err)
	}
}
