// Volume class checks: an app's large files kept as if they were its
// settings, and so pinned to the server's own disk and its app backups.
package issues

import (
	"context"
	"fmt"
	"path"
	"strings"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/store"
)

// stateLargeBytes is where a "state" volume stops looking like settings
// and small databases: past it, it is almost always files the app keeps
// (attachments, archives) or files it could make again (a cache).
const stateLargeBytes = 5 << 30

// checkVolumeStateLarge: a volume in an app's own Drive folder, of class
// state (declared or by default), holds more than stateLargeBytes. Its
// bytes stay on the disk Apps is on whatever the Large app files'
// location says, which is how an app came to keep tens of gigabytes of
// attachments on a server's small disk.
func (sc *Scanner) checkVolumeStateLarge(_ context.Context, sn *snapshot) report {
	if sc.FolderBytes == nil {
		return report{}
	}
	var rep report
	for _, a := range sn.apps {
		if a.spec == nil {
			continue
		}
		rep.evaluated = append(rep.evaluated, a.app.ID)
		for _, v := range a.spec.AllVolumes() {
			if v.EffectiveClass() != apps.ClassState || !v.IsAppData(a.app.Name) {
				continue
			}
			n, ok := sc.FolderBytes(v.Files)
			if !ok || n < stateLargeBytes {
				continue
			}
			rep.findings = append(rep.findings, store.IssueFinding{
				Kind: "volume-state-large", AppID: a.app.ID, AppName: a.app.Name, Subject: v.Name, Severity: "warning",
				Title: fmt.Sprintf("%s's %s volume holds %s", a.app.Name, v.Name, humanBytes(n)),
				Detail: fmt.Sprintf("%s (Drive/%s) is kept as the app's settings, so it stays on the disk Apps is on and travels in every backup of %s. "+
					"At %s it is more likely files the app keeps for itself, or files it can make again.", v.Name, v.Files, a.app.Name, humanBytes(n)),
				Fix: fmt.Sprintf("If they are the app's own files, give the volume class: blobs in %s's spec: they then live with the Large app files (Settings › Storage › Drive), which can be on a NAS. "+
					"If the app can make them again, give it class: cache, and Drive's backups leave it out.", a.app.Name),
				FixURL: "/apps/" + a.app.Name,
			})
		}
	}
	return rep
}

// checkVolumeExternalUnclassed: a delegated app says in its backup
// descriptor that a folder is kept outside its artifact (the contract's
// `external`: an attachment store, an archive's blobs) — the app's own
// statement that it is large — but the volume holding it is not class
// blobs, so it cannot live with the Large app files.
func (sc *Scanner) checkVolumeExternalUnclassed(ctx context.Context, sn *snapshot) report {
	if sc.FetchDescriptor == nil || !sn.dockerOK {
		return report{}
	}
	var rep report
	for _, a := range sn.apps {
		if a.spec == nil || a.deploying || !a.spec.DelegatedBackups() {
			continue
		}
		if a.app.DesiredState != "running" {
			rep.evaluated = append(rep.evaluated, a.app.ID)
			continue
		}
		if a.main == nil || a.main.State != "running" {
			continue
		}
		d, err := sc.descriptor(ctx, sn, &a)
		if err != nil {
			continue
		}
		rep.evaluated = append(rep.evaluated, a.app.ID)
		seen := map[string]bool{}
		for _, ext := range d.External {
			v, _, ok := volumeHolding(a.spec, ext.Root)
			if !ok || seen[v.Name] || v.Class == apps.ClassBlobs || !v.IsAppData(a.app.Name) {
				// Only the app's own folder in Drive: a library section
				// (net's content) is the household's, already elsewhere.
				continue
			}
			seen[v.Name] = true
			name := ext.Name
			if name == "" {
				name = path.Base(ext.Root)
			}
			rep.findings = append(rep.findings, store.IssueFinding{
				Kind: "volume-external-unclassed", AppID: a.app.ID, AppName: a.app.Name, Subject: v.Name, Severity: "info",
				Title: fmt.Sprintf("%s's %s could live with the Large app files", a.app.Name, name),
				Detail: fmt.Sprintf("%s keeps its %s (Drive/%s) outside its own backups because they are large, but the %s volume is not marked as large app files, so it stays on the disk Apps is on.",
					a.app.Name, name, v.Files, v.Name),
				Fix:    fmt.Sprintf("Give the %s volume class: blobs in %s's spec (or update the app, if its catalog entry already says so).", v.Name, a.app.Name),
				FixURL: "/apps/" + a.app.Name,
			})
		}
	}
	return rep
}

// humanBytes is n in the largest unit that keeps it above one.
func humanBytes(n int64) string {
	units := []string{"bytes", "KB", "MB", "GB", "TB"}
	f := float64(n)
	i := 0
	for f >= 1024 && i < len(units)-1 {
		f /= 1024
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%d bytes", n)
	}
	s := fmt.Sprintf("%.1f", f)
	return strings.TrimSuffix(s, ".0") + " " + units[i]
}
