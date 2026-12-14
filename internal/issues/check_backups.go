// Backup checks: configurations under which backups quietly don't happen,
// don't get verified, or wouldn't restore to the state the operator thinks.
package issues

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/backup"
	"gitea.lan/matthew/fog/internal/store"
)

// checkBackupUnscheduled: backups enabled but no hour resolves — no
// snapshots run, and (worse) the staleness dead-man's switch returns early
// for exactly this case, so nothing ever alarms about it. One setting is
// missing, so one issue is filed, for the server, however many apps it
// leaves without. A server set up before fog chose an hour itself is here
// after it updates.
func checkBackupUnscheduled(_ context.Context, sn *snapshot) report {
	globalOK := false
	if h, err := strconv.Atoi(sn.backupHourGlobal); err == nil && h >= 0 && h <= 23 {
		globalOK = true
	}
	rep := report{evaluated: []int64{0}}
	unscheduled := false
	for _, a := range sn.apps {
		if a.spec == nil {
			continue
		}
		// Each app had an issue of its own once; evaluating it resolves that.
		rep.evaluated = append(rep.evaluated, a.app.ID)
		b := a.spec.Backup
		unscheduled = unscheduled || (b != nil && b.Enabled && b.HourUTC == nil && !globalOK)
	}
	if unscheduled {
		rep.findings = append(rep.findings, store.IssueFinding{
			Kind: "backup-unscheduled", Subject: "hour", Severity: "warning",
			Title:  "Nothing is backed up on a schedule",
			Detail: "No nightly backup hour is set, so Drive, the recovery kit and every app without an hour of its own are never backed up on their own, though backups are switched on. Nothing is late either, so no other alarm says so.",
			Fix:    "Choose the nightly hour in Settings → Storage → Backups.",
			FixURL: "/settings/storage/backups#policy",
		})
	}
	return rep
}

// checkBackupUnverifiedMode: legacy volume snapshots are never
// test-restored, so their first real test is the disaster itself. Filed
// only for git-source apps — the operator's own code, which can adopt the
// contract (or already has, and only the spec is stale). An image app
// (paperless, homepage) would need upstream support the operator cannot
// add, so volume snapshots are simply the right mode for it; an issue
// whose only resolution is acknowledging it is a notification, not a
// configuration problem. Image apps stay in the evaluated set so an issue
// filed for one under the old rule resolves on the next sweep.
func checkBackupUnverifiedMode(_ context.Context, sn *snapshot) report {
	var rep report
	for _, a := range sn.apps {
		if a.spec == nil {
			continue
		}
		rep.evaluated = append(rep.evaluated, a.app.ID)
		if !a.spec.BackupsEnabled() || a.spec.DelegatedBackups() || a.spec.Source.Type != "git" {
			continue
		}
		rep.findings = append(rep.findings, store.IssueFinding{
			Kind: "backup-unverified-mode", AppID: a.app.ID, AppName: a.app.Name, Severity: "info",
			Title:  a.app.Name + " uses legacy volume backups",
			Detail: "Volume-mode snapshots are taken but never restore-verified; only fog-backup/1 artifacts get periodic test restores.",
			Fix:    "If this app implements the fog-backup/1 contract (docs/backup-contract.md), switch its backup mode to delegated on the Backups → Schedule tab. If it doesn't yet, adopting the contract is a change to the app's own code.",
			FixURL: "/apps/" + a.app.Name + "/drive?tab=schedule",
		})
	}
	return rep
}

// checkBackupSecretsDrift compares the newest artifact's secrets
// fingerprints against the vault's current values. A mismatch means
// restoring that artifact would come up under different keys than it was
// taken with — data encrypted with the old ones becomes unreadable, and
// the discrepancy is invisible until a restore is already failing.
func (sc *Scanner) checkBackupSecretsDrift(_ context.Context, sn *snapshot) report {
	if sc.SecretValue == nil {
		return report{}
	}
	var rep report
	for _, a := range sn.apps {
		if a.spec == nil || a.lastBackup == nil || a.lastBackup.Manifest == "" {
			continue
		}
		var m struct {
			SecretsFingerprint map[string]string `json:"secrets_fingerprint"`
		}
		if json.Unmarshal([]byte(a.lastBackup.Manifest), &m) != nil || len(m.SecretsFingerprint) == 0 {
			continue
		}
		var drifted []string
		failed := false
		for key, want := range m.SecretsFingerprint {
			val, err := sc.SecretValue(a.app.ID, key)
			if err != nil {
				// A vault read failing is not evidence of drift; leave the
				// app out of evaluated so nothing resolves on it either.
				sc.Log.Warn("issues: secrets drift", "app", a.app.Name, "key", key, "err", err)
				failed = true
				break
			}
			if secretFingerprint(val) != want {
				drifted = append(drifted, key)
			}
		}
		if failed {
			continue
		}
		rep.evaluated = append(rep.evaluated, a.app.ID)
		if len(drifted) == 0 {
			continue
		}
		rep.findings = append(rep.findings, store.IssueFinding{
			Kind: "backup-secrets-drift", AppID: a.app.ID, AppName: a.app.Name, Severity: "warning",
			Title:  fmt.Sprintf("%s's newest backup was taken under different secrets", a.app.Name),
			Detail: "These restore-critical secrets have changed since the newest backup: " + strings.Join(drifted, ", ") + ". Restoring it would refuse at preflight (or worse, decrypt nothing).",
			Fix:    "Take a fresh backup — or, if the change was accidental, restore the previous secret values first.",
		})
	}
	return rep
}

// secretFingerprint mirrors the contract's recipe (backup-contract.md):
// "sha256:" + first 12 hex chars of the SHA-256 of the value.
func secretFingerprint(value string) string {
	sum := sha256.Sum256([]byte(value))
	return "sha256:" + hex.EncodeToString(sum[:])[:12]
}

// checkBackupExternalUncovered: a delegated app may keep state outside its
// artifact on purpose (the contract's `external`: net's blob store, feed's
// media) — too big to archive whole every night. Something else must then
// back it up, and for a folder in Drive that is Drive's nightly snapshot,
// which reads only what changed. This files when nothing does: the folder
// is left out of Drive's backups, or it is a fog-managed volume outside
// Drive that no snapshot walks. The app's backups go on succeeding either
// way, which is what makes it worth saying.
//
// A section on a host path outside Drive is the operator's own
// arrangement (a NAS with its own backups) and is not second-guessed; nor
// is an exclusion beneath a section's root, which is a choice about part
// of a shared library.
func (sc *Scanner) checkBackupExternalUncovered(ctx context.Context, sn *snapshot) report {
	if sc.FetchDescriptor == nil || !sn.dockerOK || !sn.driveExcludesOK {
		return report{}
	}
	var rep report
	for _, a := range sn.apps {
		if a.spec == nil || a.deploying || !a.spec.DelegatedBackups() {
			continue
		}
		// Not running: no descriptor to read, and no backups being made
		// that could mislead; an issue filed while it ran resolves.
		if a.app.DesiredState != "running" {
			rep.evaluated = append(rep.evaluated, a.app.ID)
			continue
		}
		if a.main == nil || a.main.State != "running" {
			continue
		}
		d, err := sc.descriptor(ctx, sn, &a)
		if err != nil {
			continue // pg-server-mismatch reports the dead endpoint
		}
		rep.evaluated = append(rep.evaluated, a.app.ID)
		for _, ext := range d.External {
			f, ok := externalUncovered(a, ext, sn)
			if ok {
				rep.findings = append(rep.findings, f)
			}
		}
	}
	return rep
}

func externalUncovered(a appInfo, ext backup.ExternalSection, sn *snapshot) (store.IssueFinding, bool) {
	v, rest, ok := volumeHolding(a.spec, ext.Root)
	if !ok {
		return store.IssueFinding{}, false
	}
	name := ext.Name
	if name == "" {
		name = ext.Root
	}
	f := store.IssueFinding{
		Kind: "backup-external-uncovered", AppID: a.app.ID, AppName: a.app.Name, Subject: name, Severity: "warning",
		Title: fmt.Sprintf("%s's %s are in no backup", a.app.Name, name),
	}
	rel := ""
	switch {
	case v.Files != "":
		rel = path.Join(v.Files, rest)
	case v.Managed():
		f.Detail = fmt.Sprintf("%s keeps its %s (%s) outside its own backups, for something else to back up — and that folder is a fog-managed volume outside Drive, which nothing else does. The app's backups succeed without it; a restore would bring the database back and not the files.", a.app.Name, name, ext.Root)
		f.Fix = fmt.Sprintf("Move the volume into Drive (the app's Volumes: %s/%s), where Drive's nightly snapshot covers it.", apps.AppDataFolder(a.app.Name), v.Name)
		f.FixURL = "/apps/" + a.app.Name
		return f, true
	default:
		// A host path: fog's business only when it lands inside Drive.
		if sn.filesRoot == "" {
			return store.IssueFinding{}, false
		}
		r, err := filepath.Rel(sn.filesRoot, filepath.Join(v.Host, filepath.FromSlash(rest)))
		if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
			return store.IssueFinding{}, false
		}
		rel = filepath.ToSlash(r)
	}
	by := excludedBy(rel, sn.driveExcludes)
	if by == "" {
		return store.IssueFinding{}, false
	}
	f.Detail = fmt.Sprintf("%s keeps its %s (Drive/%s) outside its own backups, for Drive's nightly snapshot to cover — and %s is excluded from Drive's backups. The app's backups succeed without it; a restore would bring the database back and not the files.", a.app.Name, name, rel, by)
	f.Fix = fmt.Sprintf("In Drive, open the menu on %s and choose Include in backups. Drive's snapshot reads only the files that are new each night.", by)
	f.FixURL = "/files/" + by
	return f, true
}

// volumeHolding finds the app's volume a container path lies in — the
// deepest mount at or above it — and the path's remainder beneath it.
func volumeHolding(spec *apps.AppSpec, root string) (apps.Volume, string, bool) {
	root = path.Clean(root)
	if !path.IsAbs(root) {
		return apps.Volume{}, "", false
	}
	var best apps.Volume
	found := false
	for _, v := range spec.Volumes {
		m := path.Clean(v.Mount)
		if root != m && !strings.HasPrefix(root, strings.TrimSuffix(m, "/")+"/") {
			continue
		}
		if !found || len(m) > len(path.Clean(best.Mount)) {
			best, found = v, true
		}
	}
	if !found {
		return apps.Volume{}, "", false
	}
	return best, strings.TrimPrefix(strings.TrimPrefix(root, path.Clean(best.Mount)), "/"), true
}

// excludedBy is the excluded folder at or above a Drive-relative path, or
// "" when the path is in Drive's backups.
func excludedBy(rel string, excludes []string) string {
	for p := rel; p != "" && p != "."; p = path.Dir(p) {
		for _, e := range excludes {
			if e == p {
				return e
			}
		}
	}
	return ""
}
