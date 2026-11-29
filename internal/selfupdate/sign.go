package selfupdate

import (
	"crypto/ed25519"
	"fmt"
	"os"
	"time"

	"gitea.lan/matthew/fog/internal/selfupdate/release"
)

// How a signed release is checked is package release; what follows is the
// updater's own use of it.

// EnvAllowUnsigned turns signature checking off. It exists for a host that
// builds its own unsigned releases, and is set on the unit by hand — the
// settings page can't reach it, so a compromised account can't either.
const EnvAllowUnsigned = "FOG_UPDATE_ALLOW_UNSIGNED"

const maxManifestBytes = 1 << 20

const staleNoticeKind = "selfupdate-stale"

// staleNotice is the notice a stale manifest from source raises.
func staleNotice(e *release.StaleError, source string) string {
	when := "with no issue date"
	if !e.Issued.IsZero() {
		when = "issued " + e.Issued.UTC().Format("2 January 2006")
	}
	return fmt.Sprintf("The newest release %s offers is signed, but %s — older than the %d days fog accepts. "+
		"Either the project has gone quiet, or something between this server and its source (a stale mirror, a proxy) "+
		"is holding back newer releases. Fog keeps running as it is; it just won't update from this source.\n\n"+
		"Check that %s is where fog's releases are published now (Settings › Server › Updates), and compare it with the project's release page.",
		source, when, int(release.MaxManifestAge.Hours()/24), source)
}

const clockNoticeKind = "selfupdate-clock"

// clockNotice is the notice a release refused for its age raises when the
// source's own clock says the release is current.
func clockNotice(e *release.StaleError, now time.Time, source string) string {
	const day = "2 January 2006"
	return fmt.Sprintf("This server believes today is %s. %s, answering just now, says it is %s. "+
		"By this server's clock the newest release there (issued %s) is more than %d days old, so fog refused it, "+
		"though it is not old at all.\n\n"+
		"Fog keeps running, but it will not update until the clock is right. Check that time sync is running on the host (`timedatectl status`, or `chronyc tracking`), "+
		"and that the machine's battery-backed clock is set. This notice is taken down by the next update check that passes.",
		now.UTC().Format(day), source, e.Served.UTC().Format(day), e.Issued.UTC().Format(day), int(release.MaxManifestAge.Hours()/24))
}

// releaseKeys is the key set this updater checks against: a test's own, or
// the pinned ones.
func (u *Updater) releaseKeys() ([]ed25519.PublicKey, error) {
	if u.keys != nil {
		return u.keys, nil
	}
	return release.PinnedKeys()
}

func allowUnsigned() bool { return os.Getenv(EnvAllowUnsigned) == "1" }
