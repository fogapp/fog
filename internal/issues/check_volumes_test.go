package issues

import (
	"context"
	"strings"
	"testing"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/backup"
	"gitea.lan/matthew/fog/internal/dockerx"
	"gitea.lan/matthew/fog/internal/store"
)

func clerkInfo(files apps.Volume) appInfo {
	spec := &apps.AppSpec{
		Source: apps.Source{Type: "git"},
		Volumes: []apps.Volume{
			{Name: "storage", Mount: "/rails/storage", Files: "Apps/Clerk/storage"},
			files,
			{Name: "lib", Mount: "/lib", Files: "Content/Documents"},
		},
		Backup: &apps.BackupSpec{Enabled: true, Mode: apps.BackupModeDelegated},
	}
	return appInfo{
		app:  store.App{ID: 7, Name: "clerk", DesiredState: "running"},
		spec: spec,
		main: &dockerx.ContainerSummary{State: "running"},
	}
}

// A state volume grown past 5 GB is reported; the same volume as blobs or
// cache, and a library of any size, are not.
func TestVolumeStateLarge(t *testing.T) {
	sizes := map[string]int64{
		"Apps/Clerk/storage": 2 << 30,
		"Apps/Clerk/Files":   39 << 30,
		"Content/Documents":  90 << 30,
	}
	sc := &Scanner{FolderBytes: func(rel string) (int64, bool) { n, ok := sizes[rel]; return n, ok }}
	run := func(class string) []store.IssueFinding {
		sn := &snapshot{apps: []appInfo{clerkInfo(apps.Volume{Name: "files", Mount: "/clerk-files", Files: "Apps/Clerk/Files", Class: class})}}
		return sc.checkVolumeStateLarge(context.Background(), sn).findings
	}
	got := run("")
	if len(got) != 1 || got[0].Subject != "files" || !strings.Contains(got[0].Title, "39 GB") {
		t.Fatalf("undeclared: %+v", got)
	}
	for _, class := range []string{apps.ClassBlobs, apps.ClassCache} {
		if got := run(class); len(got) != 0 {
			t.Errorf("%s: %+v", class, got)
		}
	}
}

// The app's own word that a folder is kept outside its backups, on a
// volume not marked blobs, files a suggestion; marked, it doesn't.
func TestVolumeExternalUnclassed(t *testing.T) {
	sc := &Scanner{FetchDescriptor: func(context.Context, *store.App, *apps.AppSpec) (*backup.Descriptor, error) {
		return &backup.Descriptor{External: []backup.ExternalSection{
			{Name: "files", Kind: "cas", Root: "/clerk-files"},
			{Name: "content", Kind: "files", Root: "/lib/inbox"},
		}}, nil
	}}
	run := func(class string) []store.IssueFinding {
		sn := &snapshot{dockerOK: true, apps: []appInfo{clerkInfo(apps.Volume{Name: "files", Mount: "/clerk-files", Files: "Apps/Clerk/Files", Class: class})}}
		return sc.checkVolumeExternalUnclassed(context.Background(), sn).findings
	}
	got := run("")
	if len(got) != 1 || got[0].Subject != "files" || got[0].Severity != "info" {
		t.Fatalf("undeclared: %+v", got)
	}
	if got := run(apps.ClassBlobs); len(got) != 0 {
		t.Errorf("blobs: %+v", got)
	}
}

func TestHumanBytes(t *testing.T) {
	for n, want := range map[int64]string{12: "12 bytes", 39 << 30: "39 GB", 1536 << 20: "1.5 GB"} {
		if got := humanBytes(n); got != want {
			t.Errorf("humanBytes(%d) = %q, want %q", n, got, want)
		}
	}
}
