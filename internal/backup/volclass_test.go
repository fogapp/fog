package backup

import (
	"testing"

	"gitea.lan/matthew/fog/internal/apps"
)

func TestSkipVolumeInSnapshot(t *testing.T) {
	for name, c := range map[string]struct {
		v    apps.Volume
		skip bool
	}{
		"state":           {apps.Volume{Name: "config", Files: "Apps/Think/config"}, false},
		"cache in Drive":  {apps.Volume{Name: "c", Files: "Apps/Think/cache", Class: apps.ClassCache}, true},
		"cache managed":   {apps.Volume{Name: "c", Class: apps.ClassCache}, true},
		"blobs in Drive":  {apps.Volume{Name: "f", Files: "Apps/Think/files", Class: apps.ClassBlobs}, true},
		"blobs managed":   {apps.Volume{Name: "f", Class: apps.ClassBlobs}, false},
		"blobs elsewhere": {apps.Volume{Name: "f", Files: "Apps/Other/files", Class: apps.ClassBlobs}, false},
	} {
		if got := skipVolumeInSnapshot("think", c.v); got != c.skip {
			t.Errorf("%s: skip = %v, want %v", name, got, c.skip)
		}
	}
}
