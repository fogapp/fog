package files

import (
	"testing"
	"time"

	"gitea.lan/matthew/fog/internal/backup"
)

// A server set up a moment ago hasn't missed a night; one that has never
// managed a snapshot since has.
func TestDriveIsNotOverdueBeforeItsFirstNight(t *testing.T) {
	m := newManager(t)
	write(t, m, "Documents/a.txt", "hello")
	m.Store.SetSetting(backup.SettingBackupHourUTC, "11")
	noticed := func() bool {
		ns, err := m.Store.ActiveNotices()
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range ns {
			if n.Kind == NoticeFilesBackupStale {
				return true
			}
		}
		return false
	}
	for _, c := range []struct {
		after time.Duration
		want  bool
	}{{10 * time.Minute, false}, {20 * time.Hour, false}, {27 * time.Hour, true}} {
		now := time.Now().UTC().Add(c.after)
		m.checkStaleness(now)
		if got := noticed(); got != c.want {
			t.Errorf("%v after setup: overdue notice = %v, want %v", c.after, got, c.want)
		}
		if got := m.BackupStatus(now).Stale; got != c.want {
			t.Errorf("%v after setup: stale = %v, want %v", c.after, got, c.want)
		}
	}
}
