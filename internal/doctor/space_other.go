//go:build !darwin && !linux

package doctor

import "errors"

// freeBytes is not known on this system; the job cache needs macOS or Linux.
func freeBytes(string) (uint64, error) {
	return 0, errors.New("free space is only read on macOS and Linux")
}
