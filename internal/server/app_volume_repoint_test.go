package server

import (
	"testing"

	"gitea.lan/matthew/fog/internal/apps"
)

// Office's case: its documents were in another app's folder, which needed
// an acknowledgement. Repointed to a library, the acknowledgement goes, so
// the saved spec is one fog accepts.
func TestRepointVolumeDropsStaleAck(t *testing.T) {
	spec := &apps.AppSpec{
		Source: apps.Source{Type: "image", Image: "x:1"},
		Volumes: []apps.Volume{
			{Name: "storage", Mount: "/rails/storage"},
			{Name: "files", Mount: "/rails/files", Files: "Apps/Documents"},
		},
		AcknowledgeHostAccess: []string{"Apps/Documents"},
	}
	if !repointVolume(spec, "", "files", "Content/Documents") {
		t.Fatal("volume not found")
	}
	if spec.Volumes[1].Files != "Content/Documents" || len(spec.AcknowledgeHostAccess) != 0 {
		t.Fatalf("spec = %+v / %v", spec.Volumes[1], spec.AcknowledgeHostAccess)
	}
	if err := spec.Validate(); err != nil {
		t.Errorf("repointed spec refused: %v", err)
	}
}
