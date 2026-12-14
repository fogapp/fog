package fsx

import (
	"os"

	"golang.org/x/sys/unix"
)

// openFolder is a handle on a folder that asks for no permission on the
// folder itself: on a share that squashes root, fogd may not even list it.
func openFolder(dir string) (*os.File, error) {
	fd, err := unix.Open(dir, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), dir), nil
}
