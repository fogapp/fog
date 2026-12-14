//go:build !linux

package fsx

import (
	"errors"
	"os"
)

// openFolder needs /proc to be of use; elsewhere the path has to do.
func openFolder(string) (*os.File, error) { return nil, errors.ErrUnsupported }
