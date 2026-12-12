//go:build darwin || linux

package doctor

import "golang.org/x/sys/unix"

// freeBytes is the space an unprivileged process may still write on the disk
// that holds dir, or its nearest existing ancestor when dir is not made yet.
func freeBytes(dir string) (uint64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(nearest(dir), &st); err != nil {
		return 0, err
	}
	return st.Bavail * uint64(st.Bsize), nil //nolint:gosec,nolintlint // A block size is positive.
}
