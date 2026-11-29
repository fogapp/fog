package store

import "testing"

func count(t *testing.T, fn func() (int64, error)) int64 {
	t.Helper()
	n, err := fn()
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// An opened error stops counting for the bell until it comes back.
func TestErrorGroupViewedUntilRegressed(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	app := testApp(t, s)

	res, err := s.IngestError(app.ID, app.Name, ingest("fp1", "abc", "e1"))
	if err != nil {
		t.Fatal(err)
	}
	if n := count(t, s.CountUnviewedErrorGroupsAll); n != 1 {
		t.Fatalf("unviewed = %d, want 1", n)
	}
	if err := s.MarkErrorGroupViewed(res.Group.ID); err != nil {
		t.Fatal(err)
	}
	if n := count(t, s.CountUnviewedErrorGroupsAll); n != 0 {
		t.Fatalf("after viewing: unviewed = %d, want 0", n)
	}
	// Another occurrence of an open, viewed group is not news.
	if _, err := s.IngestError(app.ID, app.Name, ingest("fp1", "abc", "e2")); err != nil {
		t.Fatal(err)
	}
	if n := count(t, s.CountUnviewedErrorGroupsAll); n != 0 {
		t.Fatalf("repeat: unviewed = %d, want 0", n)
	}
	// Resolved, then back on a new release: a regression counts again.
	if err := s.ResolveErrorGroup(res.Group.ID, "abc"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.IngestError(app.ID, app.Name, ingest("fp1", "def", "e3")); err != nil {
		t.Fatal(err)
	}
	if n := count(t, s.CountUnviewedErrorGroupsAll); n != 1 {
		t.Fatalf("regressed: unviewed = %d, want 1", n)
	}
	if n := count(t, s.CountOpenErrorGroupsAll); n != 1 {
		t.Fatalf("open = %d, want 1", n)
	}
}

func TestIssueViewedUntilRecurred(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	f := IssueFinding{Kind: "host-env", Subject: "x", Severity: "warning", Title: "T", Detail: "D"}

	if _, err := s.SyncIssues("host-env", []int64{0}, []IssueFinding{f}); err != nil {
		t.Fatal(err)
	}
	list, err := s.ListIssues([]string{"open"}, 10)
	if err != nil || len(list) != 1 {
		t.Fatalf("issues: %v %v", list, err)
	}
	if err := s.MarkIssueViewed(list[0].ID); err != nil {
		t.Fatal(err)
	}
	if n := count(t, s.CountUnviewedIssues); n != 0 {
		t.Fatalf("after viewing: unviewed = %d, want 0", n)
	}
	// Still true next sweep: still viewed.
	if _, err := s.SyncIssues("host-env", []int64{0}, []IssueFinding{f}); err != nil {
		t.Fatal(err)
	}
	if n := count(t, s.CountUnviewedIssues); n != 0 {
		t.Fatalf("same sweep: unviewed = %d, want 0", n)
	}
	// Resolves, then comes back: counts again.
	if _, err := s.SyncIssues("host-env", []int64{0}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SyncIssues("host-env", []int64{0}, []IssueFinding{f}); err != nil {
		t.Fatal(err)
	}
	if n := count(t, s.CountUnviewedIssues); n != 1 {
		t.Fatalf("recurred: unviewed = %d, want 1", n)
	}
}

func TestNoticeViewedUntilPostedAgain(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	if err := s.CreateNotice("deploy-key", "manor", "Revoke", "body"); err != nil {
		t.Fatal(err)
	}
	ns, err := s.ActiveNotices()
	if err != nil || len(ns) != 1 {
		t.Fatalf("notices: %v %v", ns, err)
	}
	if err := s.MarkNoticeViewed(ns[0].ID); err != nil {
		t.Fatal(err)
	}
	if n := count(t, s.CountUnviewedNotices); n != 0 {
		t.Fatalf("after viewing: unviewed = %d, want 0", n)
	}
	if err := s.CreateNotice("deploy-key", "manor", "Revoke again", "body"); err != nil {
		t.Fatal(err)
	}
	if n := count(t, s.CountUnviewedNotices); n != 1 {
		t.Fatalf("posted again: unviewed = %d, want 1", n)
	}
}
