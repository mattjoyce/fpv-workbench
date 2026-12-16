package serve

import (
	"context"
	"sync"

	"github.com/mattjoyce/fpv-workbench/internal/resolver"
)

// flights runs one making of each key at a time. The map is guarded by mu,
// and a flight's err is written before its done channel closes.
type flights struct {
	mu sync.Mutex
	m  map[string]*flight
}
type flight struct {
	done chan struct{}
	err  error
}

// do starts run unless one for the key is under way, then waits for it or for
// ctx. A caller who stops waiting does not stop the run.
func (f *flights) do(ctx context.Context, key resolver.Key, run func() error) error {
	name, err := key.Path()
	if err != nil {
		return err
	}
	f.mu.Lock()
	if f.m == nil {
		f.m = map[string]*flight{}
	}
	fl, running := f.m[name]
	if !running {
		fl = &flight{done: make(chan struct{})}
		f.m[name] = fl
		go func() {
			fl.err = run()
			f.mu.Lock()
			delete(f.m, name)
			f.mu.Unlock()
			close(fl.done)
		}()
	}
	f.mu.Unlock()
	select {
	case <-fl.done:
		return fl.err
	case <-ctx.Done():
		return ctx.Err()
	}
}
