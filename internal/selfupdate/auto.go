package selfupdate

import (
	"log/slog"
	"strconv"
	"strings"
	"time"

	"gitea.lan/matthew/fog/internal/store"
)

// Automatic updates: with the setting on, a release the routine check
// (Loop) finds is queued as if the operator had asked for it. The queue is
// what makes that safe to do unasked — it installs only once no app is
// deploying or updating, and holds back the deploys fog would start itself
// until it has — and the rollback guard is what makes it safe to do with
// nobody watching: a release that doesn't come up healthy is put back, and
// marked ignored, so it is not installed a second time.

const (
	// SettingAutoUpdate is "on" when fog installs its own releases unasked.
	SettingAutoUpdate = "update_auto"
	// AutoActor is who a queued update is by when fog queued it itself.
	AutoActor = "auto-update"
	// autoStoodDownKey is "<version>@<unix>": the release an automatic
	// update gave up on, and when. That release is left alone for
	// autoRetryAfter; a newer one is tried at once.
	autoStoodDownKey = "update_auto_stood_down"
	autoRetryAfter   = 24 * time.Hour
)

// ValidAutoSetting is the settings handler's check.
func ValidAutoSetting(v string) bool { return v == "" || v == "on" || v == "off" }

// AutoEnabled reports whether fog installs its own releases unasked.
func (u *Updater) AutoEnabled() bool {
	if u.Store == nil {
		return false
	}
	v, _ := u.Store.GetSetting(SettingAutoUpdate)
	return v == "on"
}

// autoQueue queues the release a check just found, when automatic updates
// are on and nothing says to leave this one alone, and reports whether an
// update is now queued.
func (u *Updater) autoQueue(res CheckResult) bool {
	if !u.AutoEnabled() || !res.UpdateAvailable || res.LatestVersion == "" {
		return false
	}
	// Ignored by the operator, or by the guard that rolled it back.
	if ignored, _ := u.Store.GetSetting(store.SettingIgnoredUpdateVersion); ignored == res.LatestVersion {
		return false
	}
	if u.autoStoodDown(res.LatestVersion) {
		return false
	}
	if _, err := u.Queue(AutoActor); err != nil {
		// Local patches, most likely: Maintenance owns that update.
		slog.Default().With("component", "selfupdate").Info("automatic update not queued", "version", res.LatestVersion, "why", err)
		return false
	}
	return true
}

func (u *Updater) autoStoodDown(version string) bool {
	v, _ := u.Store.GetSetting(autoStoodDownKey)
	ver, at, ok := strings.Cut(v, "@")
	if !ok || ver != version {
		return false
	}
	secs, err := strconv.ParseInt(at, 10, 64)
	return err == nil && u.now().Sub(time.Unix(secs, 0)) < autoRetryAfter
}

// autoStandDown records that an automatic update of version was given up.
func (u *Updater) autoStandDown(version string) {
	u.Store.SetSetting(autoStoodDownKey, version+"@"+strconv.FormatInt(u.now().Unix(), 10))
}
