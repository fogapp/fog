package backup

import (
	"context"
	"log/slog"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"gitea.lan/matthew/fog/internal/store"
	"gitea.lan/matthew/fog/internal/store/storetest"
)

func TestScheduleNightly(t *testing.T) {
	st, err := storetest.Open(filepath.Join(t.TempDir(), "fog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	hour := func() string { v, _ := st.GetSetting(SettingBackupHourUTC); return v }

	// Three in the morning where the server is, kept in UTC.
	pacific := time.FixedZone("PST", -8*3600)
	if err := ScheduleNightly(st, time.Date(2026, 12, 14, 20, 0, 0, 0, pacific)); err != nil {
		t.Fatal(err)
	}
	if hour() != "11" {
		t.Errorf("hour = %q, want 11", hour())
	}
	st.SetSetting(SettingBackupHourUTC, "0")
	if err := ScheduleNightly(st, time.Now()); err != nil || hour() != "0" {
		t.Errorf("an hour already set became %q (%v)", hour(), err)
	}
}

// An app just installed has its first backup the first night after, not at
// once: its containers may not exist yet.
func TestScheduledBackupsWaitForTheFirstNight(t *testing.T) {
	st, err := storetest.Open(filepath.Join(t.TempDir(), "fog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	app, err := st.CreateApp("net")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateRevision(app.ID, `{"source":{"type":"image","image":"net:1"},"backup":{"enabled":true}}`, "", "t"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	st.SetSetting(SettingBackupHourUTC, strconv.Itoa(now.Add(-2*time.Hour).Hour()))
	st.SetSetting(store.SettingSetupGuide, store.GuideOpen)
	tried := 0
	// Hold is asked just before a due app's turn, and turns it away.
	m := &Manager{Store: st, DataDir: t.TempDir(), Log: slog.New(slog.DiscardHandler),
		Notify: func(string, string, bool) {}, Hold: func() bool { tried++; return true }}
	m.runDue(context.Background(), now)
	if tried != 0 {
		t.Error("an app installed a moment ago was backed up at once")
	}
	// Only what is fog's to say: this machine's own disk may be nearly full.
	notices, _ := st.ActiveNotices()
	for _, n := range notices {
		if n.Kind == NoticeRecoveryKitUnscheduled || n.Kind == NoticeBackupFailed {
			t.Errorf("on a server still being set up: %+v", n)
		}
	}
	m.runDue(context.Background(), now.Add(24*time.Hour))
	if tried != 1 {
		t.Errorf("the night after, tried %d times, want 1", tried)
	}
}
