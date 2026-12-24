package store

import (
	"database/sql"
	"time"
)

// Setting keys used across fogd. Settings are operator-facing knobs edited
// through the UI; process-level knobs (paths, ports) stay in package config.
const (
	SettingBaseDomain = "base_domain" // e.g. home.mjw.io
	// SettingRootApp names the app the base domain itself sends people to:
	// <domain> redirects to the app's own address. Empty: <domain> answers
	// nothing of its own.
	SettingRootApp    = "root_app"
	SettingServerName = "server_name" // display name for the dashboard
	SettingSetupDone  = "setup_done"  // "1" once the first-run wizard completes

	// SettingSetupGuide is the rest of first-run setup, after the account:
	// the screen it has reached and what was chosen, as JSON. Absent on a
	// fog that finished it, or was set up before there was one.
	SettingSetupGuide = "setup_guide"
	// GuideOpen is the guide as it starts: nothing chosen yet.
	GuideOpen = "{}"

	// SettingIgnoredUpdateVersion is the fogd release the operator
	// dismissed; the inbox stays quiet about it until a newer one ships.
	SettingIgnoredUpdateVersion = "ignored_update_version"

	// A USB install preseeds the admin account and mints a one-shot login
	// token so the browser that drove the installer lands on the dashboard
	// already signed in. Only the token's digest ever touches disk.
	SettingClaimDigest  = "claim_token_digest"
	SettingClaimExpires = "claim_token_expires" // RFC3339 deadline
	SettingClaimUser    = "claim_token_user"    // username the token signs in
)

func (s *Store) GetSetting(key string) (string, error) {
	var v string
	err := s.rdb.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&v)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return v, err
}

// SettingChangedAt is when a setting was last written, zero when it isn't set.
func (s *Store) SettingChangedAt(key string) (time.Time, error) {
	var at string
	err := s.rdb.QueryRow(`SELECT updated_at FROM settings WHERE key = ?`, key).Scan(&at)
	if err == sql.ErrNoRows {
		return time.Time{}, nil
	}
	return parseTime(at), err
}

func (s *Store) SetSetting(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		key, value, now())
	return err
}

// SetSettings writes several settings as one: all of them, or on an error
// none. A form that saves five settings must not leave three of them saved
// when the fourth fails.
func (s *Store) SetSettings(values map[string]string) error {
	if len(values) == 0 {
		return nil
	}
	return s.withTx(func(tx *sql.Tx) error {
		at := now()
		for k, v := range values {
			if _, err := tx.Exec(`INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
				ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, k, v, at); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) DeleteSetting(key string) error {
	_, err := s.db.Exec(`DELETE FROM settings WHERE key = ?`, key)
	return err
}

func (s *Store) AllSettings() (map[string]string, error) {
	m := map[string]string{}
	err := queryEach(s.db, func(sc scanner) error {
		var k, v string
		if err := sc.Scan(&k, &v); err != nil {
			return err
		}
		m[k] = v
		return nil
	}, `SELECT key, value FROM settings`)
	if err != nil {
		return nil, err
	}
	return m, nil
}
