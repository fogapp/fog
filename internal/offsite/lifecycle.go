package offsite

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"gitea.lan/matthew/fog/internal/store"
)

// A bucket's lifecycle rule decides how long a hidden object — a backup
// piece retention let go — is kept, and billed, before the provider
// deletes it. Fog sets one when it makes a Backblaze bucket; a bucket it
// adopted keeps whatever rule it had, possibly none, and a bucket with
// none keeps every superseded backup forever. The nightly sync reads the
// rule back so the issues sweep can say so (offsite-lifecycle).

// LifecycleSetting is the settings key a target's last-read rule is kept
// under: the days hidden files are kept, "0" for none (kept forever), or
// absent when it hasn't been read (not Backblaze, or the read failed).
func LifecycleSetting(target string) string { return "offsite_lifecycle_days_" + target }

// readLifecycle reads a Backblaze target's hidden-file expiry with the key
// fog keeps for it (which may list and read buckets) and records it. Any
// other provider, or a read that fails, records nothing: an unknown rule is
// not reported as a missing one.
func (m *Manager) readLifecycle(ctx context.Context, t *store.OffsiteTarget) {
	if t.Provider != "b2" {
		return
	}
	keyID, secret, err := m.credentials(t.Name)
	if err != nil {
		return
	}
	hc := m.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: time.Minute}
	}
	base := m.B2AuthURL
	if base == "" {
		base = b2AuthURL
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	api, err := b2Authorize(ctx, hc, base, keyID, secret)
	if err != nil {
		m.Log.Warn("offsite: reading the bucket's lifecycle rule", "target", t.Name, "err", err)
		return
	}
	b, err := api.findBucket(ctx, t.Bucket)
	if err != nil || b == nil {
		m.Log.Warn("offsite: reading the bucket's lifecycle rule", "target", t.Name, "err", err)
		return
	}
	m.Store.SetSetting(LifecycleSetting(t.Name), strconv.Itoa(b.lifecycleDays()))
}

// Lifecycle is a target's last-read hidden-file expiry in days (0: none,
// hidden files are kept forever); ok is false when it has never been read.
func Lifecycle(st *store.Store, target string) (days int, ok bool) {
	v, _ := st.GetSetting(LifecycleSetting(target))
	if v == "" {
		return 0, false
	}
	d, err := strconv.Atoi(v)
	if err != nil {
		return 0, false
	}
	return d, true
}
