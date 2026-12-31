// Package serve serves the explorer from Anam facts and derived cache values.
package serve

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/anam"
	"github.com/mattjoyce/fpv-workbench/internal/clean"
	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/ductileclient"
	"github.com/mattjoyce/fpv-workbench/internal/jobs"
)

// ErrListen means the explorer could not bind its address or stopped serving.
var ErrListen = errors.New("cannot serve")

// ErrShutdown means open requests could not be closed when the time to stop ended.
var ErrShutdown = errors.New("did not stop in time")

// shutdownGrace is how long requests have to finish after the context ends.
const shutdownGrace = 5 * time.Second

// Options supplies the process log. Addresses lists the machine's interface
// addresses for a "tailnet" listen address, and is the real list when nil.
type Options struct {
	Log        *slog.Logger
	Addresses  func() ([]netip.Addr, error)
	ConfigPath string
	Executable string
}

// Run listens until ctx ends, then gives HTTP requests five seconds to stop.
func Run(ctx context.Context, cfg config.Config, opts Options) error {
	if ctx.Err() != nil {
		return nil
	}
	log := opts.Log
	if log == nil {
		log = slog.Default()
	}
	address, err := resolveListen(cfg.ListenAddress, opts.Addresses)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", address)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrListen, err)
	}
	store, err := jobs.Open(cfg.CacheDir)
	if err != nil {
		return errors.Join(err, ln.Close())
	}
	defer func() {
		if e := store.Close(); e != nil {
			log.Error("cache close failed", "error", e)
		}
	}()
	queue, err := jobs.NewQueue(store, jobs.Policy{Timeout: cfg.JobTimeout, Restarts: cfg.WorkerRestarts, Window: cfg.WorkerRestartWindow})
	if err != nil {
		return errors.Join(err, ln.Close())
	}
	defer queue.Close()
	client, err := anam.New(cfg.AnamURL, cfg.TokenFile, 10*time.Second)
	if err != nil {
		return errors.Join(err, ln.Close())
	}
	defer client.Close()
	views := newHolder()
	refreshCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		(&refresher{views: views, reader: anam.NewReader(client), client: client, cfg: cfg, log: log}).run(refreshCtx)
	}()
	jobMgr := newJobManager(cfg.JobsTokenFile, opts.ConfigPath, opts.Executable, log)
	srv := newServer(log, views, cfg, store, queue, jobMgr)
	err = runHTTP(ctx, ln, srv.handler(), shutdownGrace, log)
	jobMgr.Close()
	cancel()
	<-done
	return err
}

// runHTTP serves until ctx ends. Request contexts end with ctx, so a request
// waiting on a clip or a slot stops at once. A request that ignores its
// context is closed after grace, and that is still a normal stop. Only a
// failure to close or to serve is an error.
func runHTTP(ctx context.Context, ln net.Listener, h http.Handler, grace time.Duration, log *slog.Logger) error {
	base, stopRequests := context.WithCancel(context.Background())
	defer stopRequests()
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second, BaseContext: func(net.Listener) context.Context { return base }}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	select {
	case err := <-done:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("%w: %w", ErrListen, err)
	case <-ctx.Done():
	}
	stopRequests()
	stop, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()
	var err error
	if e := srv.Shutdown(stop); e != nil {
		if c := srv.Close(); c != nil {
			err = fmt.Errorf("%w: %w", ErrShutdown, errors.Join(e, c))
		} else {
			log.Warn("closed requests still open when the stop grace ended", "grace", grace)
		}
	}
	if serveErr := <-done; !errors.Is(serveErr, http.ErrServerClosed) {
		err = errors.Join(err, fmt.Errorf("%w: %w", ErrListen, serveErr))
	}
	return err
}

func newServer(log *slog.Logger, views *holder, cfg config.Config, store *jobs.Store, queue *jobs.Queue, jobMgr *jobManager) *server {
	var ductile *ductileclient.Client
	if cfg.QueueURL != "" {
		ductile = ductileclient.New(cfg.QueueURL, cfg.QueueTokenFile)
	}
	return &server{
		log:          log,
		views:        views,
		cfg:          cfg,
		store:        store,
		queue:        queue,
		jobMgr:       jobMgr,
		ductile:      ductile,
		previewCache: clean.NewPreviewCache(),
		previewSem:   make(chan struct{}, previewConcurrency),
	}
}
