package store

import (
	"testing"
)

// The batched read answers per ref — by handle or by uid — with unset prefs
// as "{}", each person's own subscriptions, and unknown refs absent.
func TestNotifyRecipients(t *testing.T) {
	t.Parallel()

	s := testStore(t)
	ann, _ := s.CreatePerson("ann", "Ann", PersonRoleMember)
	bob, _ := s.CreatePerson("bob", "Bob", PersonRoleMember)
	if _, err := s.MergePersonPrefs(ann, `{"pushEnabled":true}`); err != nil {
		t.Fatal(err)
	}
	for _, d := range []struct {
		person   int64
		endpoint string
	}{{ann, "https://push/a1"}, {ann, "https://push/a2"}, {bob, "https://push/b1"}} {
		if err := s.PutPushSub(d.person, 0, d.endpoint, "p", "a"); err != nil {
			t.Fatal(err)
		}
	}
	// Only the person whose subscription it is can remove it.
	if gone, err := s.DeletePersonPushSub(bob, "https://push/a2"); err != nil || gone {
		t.Fatalf("bob removed ann's subscription: %v, %v", gone, err)
	}
	if gone, err := s.DeletePersonPushSub(ann, "https://push/a2"); err != nil || !gone {
		t.Fatalf("ann removing her own: %v, %v", gone, err)
	}
	bobRow, _ := s.PersonByID(bob)

	refs := []string{"ann", bobRow.UID, "nobody", "01ARZ3NDEKTSV4RRFFQ69G5FAV"}
	got, err := s.NotifyRecipients(refs)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d recipients, want 2: %+v", len(got), got)
	}
	if r := got["ann"]; r.PersonID != ann || r.Handle != "ann" || r.Prefs != `{"pushEnabled":true}` {
		t.Errorf("ann: %+v", r)
	}
	if r := got[bobRow.UID]; r.PersonID != bob || r.Prefs != "{}" {
		t.Errorf("bob by uid: %+v, want unset prefs as {}", r)
	}
	if subs := got["ann"].Subs; len(subs) != 1 || subs[0].Endpoint != "https://push/a1" {
		t.Errorf("ann's subs = %+v, want only the one she kept", subs)
	}
	if subs := got[bobRow.UID].Subs; len(subs) != 1 || subs[0].Endpoint != "https://push/b1" {
		t.Errorf("bob's subs = %+v", subs)
	}
	if empty, err := s.NotifyRecipients(nil); err != nil || len(empty) != 0 {
		t.Errorf("no refs: %v, %v", empty, err)
	}
}

// An endpoint is one browser's: filed again by someone else, it is theirs.
func TestPushSubMovesWithItsBrowser(t *testing.T) {
	t.Parallel()

	s := testStore(t)
	ann, _ := s.CreatePerson("ann", "Ann", PersonRoleMember)
	bob, _ := s.CreatePerson("bob", "Bob", PersonRoleMember)
	s.PutPushSub(ann, 0, "https://push/shared", "p", "a")
	s.PutPushSub(bob, 0, "https://push/shared", "p2", "a2")
	got, _ := s.NotifyRecipients([]string{"ann", "bob"})
	if len(got["ann"].Subs) != 0 || len(got["bob"].Subs) != 1 || got["bob"].Subs[0].P256dh != "p2" {
		t.Fatalf("after bob filed ann's endpoint: %+v", got)
	}
}

// Each owner of a share of the preferences saves its own keys and leaves
// the rest alone.
func TestMergePersonPrefs(t *testing.T) {
	t.Parallel()

	s := testStore(t)
	ann, _ := s.CreatePerson("ann", "Ann", PersonRoleMember)
	if _, err := s.MergePersonPrefs(ann, `{"ntfyTopic":"ann-phone","pushEnabled":true}`); err != nil {
		t.Fatal(err)
	}
	out, err := s.MergePersonPrefs(ann, `{"receipts":true,"pushEnabled":false}`)
	if err != nil {
		t.Fatal(err)
	}
	if out != `{"ntfyTopic":"ann-phone","pushEnabled":false,"receipts":true}` {
		t.Fatalf("merged prefs = %s", out)
	}
	if stored, _ := s.PersonPrefs(ann); stored != out {
		t.Fatalf("stored %s, returned %s", stored, out)
	}
	if _, err := s.MergePersonPrefs(ann, `not json`); err == nil {
		t.Fatal("a patch that is not an object was taken")
	}
}

// Whoever listens hears of each notice once it is stored, a replaced one
// included.
func TestOnNoticeHearsEachPost(t *testing.T) {
	t.Parallel()

	s := testStore(t)
	var heard []string
	s.OnNotice(func(kind, app, title, body string) { heard = append(heard, kind+"/"+app+": "+title+" — "+body) })
	if err := s.CreateNotice("backup.stale", "hub", "Backups are overdue", "three days"); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateNotice("backup.stale", "hub", "Backups are overdue", "four days"); err != nil {
		t.Fatal(err)
	}
	if len(heard) != 2 || heard[0] != "backup.stale/hub: Backups are overdue — three days" || heard[1] != "backup.stale/hub: Backups are overdue — four days" {
		t.Fatalf("heard %q", heard)
	}
}
