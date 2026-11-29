package apps

import (
	"context"
	"errors"
	"strings"
	"testing"

	"gitea.lan/matthew/fog/internal/store"
)

// An app that has no backup producer was switched to delegated backups and
// then failed every scheduled backup, taking none. The switch is refused
// unless the running app answers the contract; saves that don't switch ask
// the app nothing.
func TestSwitchToDelegatedAsksTheApp(t *testing.T) {
	ctx := context.Background()
	e, _ := routeEngine(t, "")
	asked := 0
	var answer error
	e.AnswersBackupContract = func(_ context.Context, app *store.App, spec *AppSpec) error {
		asked++
		if app.Name != "a" || spec.DelegatedBackups() {
			t.Errorf("asked %s with a delegated spec=%v; want a as it runs now", app.Name, spec.DelegatedBackups())
		}
		return answer
	}
	with := func(mode string) *AppSpec {
		s := routed("a.example.com")
		s.Backup = &BackupSpec{Enabled: true, Mode: mode}
		return s
	}
	if err := e.Create(ctx, "a", with(""), nil, "t"); err != nil {
		t.Fatal(err)
	}
	if err := e.UpdateSpec(ctx, "a", with(BackupModeVolumes), nil, "", "t"); err != nil || asked != 0 {
		t.Fatalf("a save in volume mode: err %v, asked %d times", err, asked)
	}

	answer = errors.New("app answered HTTP 404 for the backup descriptor: 404 page not found")
	err := e.UpdateSpec(ctx, "a", with(BackupModeDelegated), nil, "", "t")
	if err == nil || !strings.Contains(err.Error(), "404 page not found") {
		t.Fatalf("switching an app with no producer: %v", err)
	}
	a, _ := e.Store.AppByName("a")
	if spec, _ := LatestSpec(e.Store, a.ID); spec.DelegatedBackups() {
		t.Fatal("the refused switch was saved")
	}

	answer = nil
	if err := e.UpdateSpec(ctx, "a", with(BackupModeDelegated), nil, "", "t"); err != nil {
		t.Fatalf("switching an app that answers: %v", err)
	}
	// Already delegated: saved without asking, so it can be while down.
	asked, answer = 0, errors.New("down")
	if err := e.UpdateSpec(ctx, "a", with(BackupModeDelegated), nil, "", "t"); err != nil || asked != 0 {
		t.Fatalf("a save that keeps delegated mode: err %v, asked %d times", err, asked)
	}
}
