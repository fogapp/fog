//go:build unix

package fsx

import "syscall"

// DiskSpace reports the size of the filesystem holding path and the bytes
// an unprivileged writer has left on it (Bavail, not Bfree: root's reserve
// is not room fog can count on). It is a bare statfs: a path that may sit
// on a dead network mount goes through nas.Statfs, which doesn't hang.
func DiskSpace(path string) (total, avail uint64, err error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0, err
	}
	bsize := uint64(st.Bsize)
	return uint64(st.Blocks) * bsize, uint64(st.Bavail) * bsize, nil
}
