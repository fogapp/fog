package selfupdate

import (
	"context"
	"path/filepath"
	"testing"

	"gitea.lan/matthew/fog/internal/notify"
	"gitea.lan/matthew/fog/internal/store/storetest"
)

// With the Internet down and the source on it, "Check for updates" answers
// at once with the last result, and the loop's pass neither asks nor counts
// a failure — so no "can't reach its update source" notice follows an
// outage around.
func TestCheckWaitsOutAnOutage(t *testing.T) {
	st, err := storetest.Open(filepath.Join(t.TempDir(), "fog.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	st.SetSetting(SettingUpdateBaseURL, "https://releases.example/fog")
	var asked []string
	u := &Updater{Store: st, Unreachable: func(target string) bool {
		asked = append(asked, target)
		return true
	}}

	res := u.Check(context.Background())
	if !res.Offline || res.Error != "" || res.CurrentVersion == "" {
		t.Fatalf("Check while offline: %+v", res)
	}
	if len(asked) != 1 || asked[0] != "https://releases.example/fog" {
		t.Fatalf("the monitor was asked about %v", asked)
	}

	streak := &notify.FailStreak{Store: st, Kind: "selfupdate-unreachable", Threshold: 1}
	var pushed []string
	for range 5 {
		u.checkOnce(context.Background(), streak, func(title, _ string, _ bool) { pushed = append(pushed, title) })
	}
	if n, _ := st.CountActiveNotices(); n != 0 || len(pushed) != 0 || streak.Streak("") != 0 {
		t.Fatalf("an outage raised %d notices, pushed %v, streak %d", n, pushed, streak.Streak(""))
	}
}
