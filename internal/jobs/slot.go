package jobs

import (
	"errors"
	"fmt"
	"os"
)

// ErrBusy means another job or prune owns the heavy slot.
var ErrBusy = errors.New("heavy slot busy")

// ErrWedged means a tool survived its kill and still holds the heavy slot.
var ErrWedged = errors.New("heavy slot wedged")

func (s *Store) slot() (*os.File, error) {
	f, err := s.root.OpenFile("heavy.lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	err = tryLock(f)
	switch {
	case errors.Is(err, ErrBusy):
		// A wedged tool holds the lock it inherited, so busy may mean wedged.
		if why, _ := s.Wedged(); why != "" {
			err = fmt.Errorf("%w: %s", ErrWedged, why)
		}
	case err == nil:
		var why string
		if why, err = s.Wedged(); err == nil && why != "" {
			err = fmt.Errorf("%w: %s", ErrWedged, why)
		} else if err == nil {
			err = s.clearStaleWedge()
		}
	}
	if err != nil {
		return nil, errors.Join(err, f.Close())
	}
	return f, nil
}
