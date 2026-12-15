// Package serve serves the explorer from Anam facts and derived cache values.
package serve

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/anam"
	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/jobs"
)

// Options supplies the process log.
type Options struct{ Log *slog.Logger }

// Run listens until ctx ends, then gives HTTP requests five seconds to stop.
func Run(ctx context.Context, cfg config.Config, opts Options) error {
	log := opts.Log
	if log == nil {
		log = slog.Default()
	}
	address, err := resolveListen(cfg.ListenAddress)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", address)
	if err != nil {
		return err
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
	err = runHTTP(ctx, ln, (&server{log: log, views: views, cfg: cfg, store: store, queue: queue}).handler())
	cancel()
	<-done
	return err
}
func runHTTP(ctx context.Context, ln net.Listener, h http.Handler) error {
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := srv.Shutdown(stop)
	if err != nil {
		err = errors.Join(err, srv.Close())
	}
	if serveErr := <-done; !errors.Is(serveErr, http.ErrServerClosed) {
		err = errors.Join(err, serveErr)
	}
	return err
}
