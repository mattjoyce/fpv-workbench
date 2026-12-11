package jobs

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
)

// ErrBusy means another job or prune owns the heavy slot.
var ErrBusy = errors.New("heavy slot busy")

// ErrWedged means a timed-out tool could not be stopped within the kill bound.
var ErrWedged = errors.New("heavy slot wedged")

// Wedged reports the persisted reason, or an empty string for a healthy slot.
func (s *Store) Wedged() (string, error) {
	b, err := s.root.ReadFile("heavy.wedged")
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return string(b), err
}
func (s *Store) slot() (*os.File, error) {
	f, err := s.root.OpenFile("heavy.lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	err = tryLock(f)
	if err == nil {
		var reason string
		reason, err = s.Wedged()
		if reason != "" {
			err = fmt.Errorf("%w: %s", ErrWedged, reason)
		}
	}
	if err != nil {
		return nil, errors.Join(err, f.Close())
	}
	return f, nil
}
