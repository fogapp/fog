package flare

import (
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"gitea.lan/matthew/fog/internal/store"
	"gitea.lan/matthew/fog/internal/store/storetest"
)

// fakeLedger knows of an outage or not, and counts what it is handed.
type fakeLedger struct {
	covering bool
	absorbed map[string]int
}

func (f *fakeLedger) Covering(time.Time) (int64, bool) { return 7, f.covering }
func (f *fakeLedger) Absorb(id int64, app string) {
	if f.absorbed == nil {
		f.absorbed = map[string]int{}
	}
	f.absorbed[app]++
}

const lostEvent = `{"event_id":"%s","platform":"ruby","exception":{"values":[
	{"type":"ActiveRecord::ConnectionNotEstablished","value":"connection to server at \"172.30.2.99\", port 5432 failed: Connection refused"}]}}`

func outageFixture(t *testing.T) (*Processor, *fakeLedger, *store.App, *[]func()) {
	t.Helper()
	s, err := storetest.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	app, err := s.CreateApp("hub")
	if err != nil {
		t.Fatal(err)
	}
	led := &fakeLedger{}
	var pending []func()
	p := &Processor{Store: s, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Outages: led,
		After: func(_ time.Duration, f func()) { pending = append(pending, f) }}
	return p, led, app, &pending
}

func groups(t *testing.T, p *Processor, app *store.App) []store.ErrorGroup {
	t.Helper()
	gs, err := p.Store.ListErrorGroups(app.ID, "", 50)
	if err != nil {
		t.Fatal(err)
	}
	return gs
}

func TestOutageAbsorbsLostConnections(t *testing.T) {
	t.Parallel()
	p, led, app, pending := outageFixture(t)
	led.covering = true
	var transitions int
	p.OnTransition = func(*store.App, *store.ErrorGroup) { transitions++ }

	if _, err := p.IngestEvent(app, []byte(fmt.Sprintf(lostEvent, "e1"))); err != nil {
		t.Fatal(err)
	}
	if led.absorbed["hub"] != 1 || len(groups(t, p, app)) != 0 || transitions != 0 || len(*pending) != 0 {
		t.Fatalf("absorbed=%v groups=%d transitions=%d held=%d", led.absorbed, len(groups(t, p, app)), transitions, len(*pending))
	}

	// Any other error is filed as ever, outage or not.
	other := `{"event_id":"e2","exception":{"values":[{"type":"PG::UndefinedColumn","value":"column x does not exist"}]}}`
	if _, err := p.IngestEvent(app, []byte(other)); err != nil {
		t.Fatal(err)
	}
	if len(groups(t, p, app)) != 1 || transitions != 1 {
		t.Fatal("an unrelated error during an outage must still open its group")
	}
}

func TestHeldErrorJoinsTheOutageTheWatcherSawLate(t *testing.T) {
	t.Parallel()
	p, led, app, pending := outageFixture(t)

	if _, err := p.IngestEvent(app, []byte(fmt.Sprintf(lostEvent, "e1"))); err != nil {
		t.Fatal(err)
	}
	if len(*pending) != 1 || len(groups(t, p, app)) != 0 {
		t.Fatal("an uncovered lost connection is held, not filed")
	}
	led.covering = true // the watcher has since seen the cluster go
	(*pending)[0]()
	if led.absorbed["hub"] != 1 || len(groups(t, p, app)) != 0 {
		t.Fatalf("held error should join the outage: absorbed=%v", led.absorbed)
	}
}

func TestHeldErrorWithNoOutageIsFiled(t *testing.T) {
	t.Parallel()
	p, _, app, pending := outageFixture(t)

	if _, err := p.IngestEvent(app, []byte(fmt.Sprintf(lostEvent, "e1"))); err != nil {
		t.Fatal(err)
	}
	(*pending)[0]()
	gs := groups(t, p, app)
	if len(gs) != 1 || gs[0].ErrorClass != "ActiveRecord::ConnectionNotEstablished" {
		t.Fatalf("no outage: the error is news, filed as ever: %+v", gs)
	}
	if p.held != 0 {
		t.Fatalf("held count leaked: %d", p.held)
	}
}

func TestRefusalIsNeverAbsorbed(t *testing.T) {
	t.Parallel()
	p, led, app, pending := outageFixture(t)
	led.covering = true
	slots := `{"event_id":"e1","exception":{"values":[{"type":"ActiveRecord::ConnectionNotEstablished",
		"value":"connection to server at \"172.30.0.100\", port 5432 failed: FATAL:  remaining connection slots are reserved for roles with the SUPERUSER attribute"}]}}`
	if _, err := p.IngestEvent(app, []byte(slots)); err != nil {
		t.Fatal(err)
	}
	if len(groups(t, p, app)) != 1 || len(led.absorbed) != 0 || len(*pending) != 0 {
		t.Fatal("running out of connection slots is a problem to fix, outage or not")
	}
}

func TestHoldIsBounded(t *testing.T) {
	t.Parallel()
	p, _, app, pending := outageFixture(t)
	p.held = maxHeld
	if _, err := p.IngestEvent(app, []byte(fmt.Sprintf(lostEvent, "e1"))); err != nil {
		t.Fatal(err)
	}
	if len(*pending) != 0 || len(groups(t, p, app)) != 1 {
		t.Fatal("past maxHeld an event is filed at once")
	}
}
