package fsx

import "os"

// CanWrite proves dir takes a write by creating and removing one file of
// fog's own, named so that an operator who ever sees one knows whose it
// is. Only a write proves it: a systemd unit's ProtectSystem and
// ProtectHome make whole trees read-only to fogd with nothing to see in
// the directory's mode or owner.
func CanWrite(dir string) error {
	f, err := os.CreateTemp(dir, ".fog-probe-*")
	if err != nil {
		return err
	}
	name := f.Name()
	f.Close()
	os.Remove(name)
	return nil
}
