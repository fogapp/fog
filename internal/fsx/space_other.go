//go:build !unix

package fsx

import "errors"

// DiskSpace is not read on this platform.
func DiskSpace(string) (total, avail uint64, err error) {
	return 0, 0, errors.New("disk space is not read on this platform")
}
