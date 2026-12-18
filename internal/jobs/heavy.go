package jobs

import (
	"context"
	"errors"
)

// WithHeavySlot runs an uncached operation while holding the same machine slot
// as queued jobs. The callback must wait for every RunTool call it starts before
// returning. Its context makes tools inherit the lock and tracks wedged groups.
func (s *Store) WithHeavySlot(ctx context.Context, run func(context.Context) error) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	lock, err := s.slot()
	if err != nil {
		return err
	}
	groups := newToolGroups()
	defer func() {
		wedge := groups.settled()
		if wedge != nil {
			err = errors.Join(err, wedge, s.writeWedge(wedge))
		}
		err = errors.Join(err, releaseSlot(lock, wedge != nil))
	}()
	env := s.env
	env.lock, env.groups = lock, groups
	return run(context.WithValue(ctx, envKey{}, env))
}
