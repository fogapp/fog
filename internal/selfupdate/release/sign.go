// Package release is what a fog release is to the things that take one:
// its version, ordered (version.go), and the signed manifest that names it,
// checked against the pinned release keys. fogd's updater (internal/
// selfupdate) checks releases by it. It imports nothing of fog's, so
// anything that takes a release can link it without fogd's store.
package release

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// A release manifest is signed: release.sh writes latest.json.sig beside
// latest.json, an ed25519 signature over the manifest's exact bytes, made
// with a key only fog's release process holds. fogd refuses a manifest whose
// signature doesn't verify against a key pinned here, and every artifact is
// then checked against the manifest's sha256 — so a mirror, a proxy, or
// anyone on the path to a plain-http source can withhold an update but can
// never hand this server a binary fog didn't release.
//
// ReleaseKeys are the public halves, base64 of the raw 32 bytes. More than
// one is how a key rotates: a release signed by the old key pins the new one
// beside it, and a later release drops the old. install.sh and
// imaging/flash.sh pin the same keys (as SPKI PEM); shellsource_test.go holds
// the copies together. A fork that releases its own builds replaces this
// list with its own key (go run ./internal/selfupdate/signtool keygen).
var ReleaseKeys = []string{
	"zrGQX7hwCDQn0KNY31d+VHb3CU2wIg/qt7CeHpDzMUg=", // fog release key, 2026-11
}

// MaxManifestAge is how old a signed manifest may be and still be used —
// install.sh, the Proxmox scripts and flash.sh hold the same 180 days
// (MAX_MANIFEST_AGE). Signatures never expire on their own, so without it a
// mirror could serve an old release, validly signed, to a fresh install
// forever, or freeze a running server on it. fog's release process signs a
// fresh manifest with every release; a project quiet for longer re-signs
// (re-runs release.sh) to stay installable.
const MaxManifestAge = 180 * 24 * time.Hour

// StaleError is a manifest that verified but is older than MaxManifestAge
// (or carries no issue date).
type StaleError struct {
	URL    string
	Issued time.Time // zero when undated
	// Served is the time the source's answer was stamped with, when it
	// carried one: a second opinion on what the time is.
	Served time.Time
}

// ClockAhead reports whether the manifest was refused only because this
// machine's clock is wrong: by the source's own time it is within
// MaxManifestAge, and that time is more than a day behind now. A day is
// far beyond any honest disagreement between two clocks, and far short of
// the months it takes to turn a current release into a stale one.
func (e *StaleError) ClockAhead(now time.Time) bool {
	return !e.Issued.IsZero() && !e.Served.IsZero() &&
		now.Sub(e.Served) > 24*time.Hour && e.Served.Sub(e.Issued) <= MaxManifestAge
}

func (e *StaleError) Error() string {
	if e.Issued.IsZero() {
		return e.URL + ": undated (made before releases carried issued_at) — refusing it"
	}
	return fmt.Sprintf("%s: issued %s, more than %d days ago — refusing it", e.URL, e.Issued.UTC().Format("2006-01-02"), int(MaxManifestAge.Hours()/24))
}

var errNoKeys = errors.New("no release keys are pinned in this build")

// PinnedKeys parses ReleaseKeys.
func PinnedKeys() ([]ed25519.PublicKey, error) {
	var keys []ed25519.PublicKey
	for _, s := range ReleaseKeys {
		b, err := base64.StdEncoding.DecodeString(s)
		if err != nil || len(b) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("pinned release key %q is malformed", s)
		}
		keys = append(keys, ed25519.PublicKey(b))
	}
	if len(keys) == 0 {
		return nil, errNoKeys
	}
	return keys, nil
}

// CheckIssued refuses a manifest whose signed issued_at is missing or older
// than MaxManifestAge.
func CheckIssued(body []byte, where string, now time.Time) error {
	var m struct {
		IssuedAt int64 `json:"issued_at"`
	}
	if err := json.Unmarshal(body, &m); err != nil {
		return fmt.Errorf("%s: not a release manifest", where)
	}
	if m.IssuedAt <= 0 {
		return &StaleError{URL: where}
	}
	if issued := time.Unix(m.IssuedAt, 0); now.Sub(issued) > MaxManifestAge {
		return &StaleError{URL: where, Issued: issued}
	}
	return nil
}

// VerifyManifestSignature checks a latest.json.sig (base64, surrounding
// whitespace ignored) over body against the pinned release keys — the
// signature only. A manifest something will act on is also checked for
// its age (CheckIssued).
func VerifyManifestSignature(body, sig []byte) error {
	keys, err := PinnedKeys()
	if err != nil {
		return err
	}
	return VerifySignature(body, sig, keys)
}

// VerifySignature checks sig over body against keys.
func VerifySignature(body, sig []byte, keys []ed25519.PublicKey) error {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sig)))
	if err != nil || len(raw) != ed25519.SignatureSize {
		return errors.New("the manifest's signature is malformed")
	}
	for _, k := range keys {
		if ed25519.Verify(k, body, raw) {
			return nil
		}
	}
	return errors.New("the manifest's signature doesn't match fog's release key")
}
