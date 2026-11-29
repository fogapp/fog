package server

import (
	"encoding/json"
	"fmt"
	"testing"

	"gitea.lan/matthew/fog/internal/apps"
)

func TestFailureReason(t *testing.T) {
	for _, tc := range []struct{ log, want string }{
		{"==> building\nstep 3/9\nERROR: build: exit status 1\n", "build: exit status 1"},
		{"==> pulling\nstopped at: context canceled", "context canceled"},
		{"==> starting rollback\nstopped: cancelled by matthew", "cancelled by matthew"},
		// An interrupted deploy has no ERROR line; its last line says why.
		{"==> swapping\ninterrupted by fogd restart", "interrupted by fogd restart"},
		// The ERROR line wins over output written after it.
		{"ERROR: no space left on device\ncleanup done\n", "no space left on device"},
		{"", ""},
	} {
		if got := failureReason(tc.log); got != tc.want {
			t.Errorf("failureReason(%q) = %q, want %q", tc.log, got, tc.want)
		}
	}
}

// The Updates tab's list: each version names the deploy that landed it,
// failures arrive alongside with their reason, and either one's whole
// output reads back — through its own app only.
func TestAppVersionsCarryDeploysAndFailures(t *testing.T) {
	t.Parallel()

	srv, h := newTestServer(t)
	srv.engine = &apps.Engine{Store: srv.store}
	cookie := setup(t, h)

	app, err := srv.store.CreateApp("web")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.store.CreateApp("other"); err != nil {
		t.Fatal(err)
	}
	rev, err := srv.store.CreateRevision(app.ID, `{"source":{"type":"image","image":"x"}}`, "", "test")
	if err != nil {
		t.Fatal(err)
	}
	ok, _ := srv.store.CreateDeploy(app.ID, rev.ID, "matthew")
	srv.store.FinishDeploy(ok, "succeeded", "==> pulling\nup")
	if err := srv.store.RecordAppVersion(app.ID, "image", "sha256:aaaa", "x@sha256:aaaa", rev.Rev, "matthew", ok); err != nil {
		t.Fatal(err)
	}
	bad, _ := srv.store.CreateDeploy(app.ID, rev.ID, "matthew")
	srv.store.FinishDeploy(bad, "failed", "==> building\nfatal: Could not resolve host: gitea.lan\nERROR: fetch failed")

	w := do(t, h, "GET", "/api/apps/web/versions", "", withCookie(cookie))
	if w.Code != 200 {
		t.Fatalf("versions: %d %s", w.Code, w.Body)
	}
	var got appVersionsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Versions) != 1 || got.Versions[0].DeployID != ok || !got.Versions[0].HasLog {
		t.Fatalf("versions = %+v", got.Versions)
	}
	if len(got.Failed) != 1 || got.Failed[0].ID != bad || got.Failed[0].Reason != "fetch failed" || !got.Failed[0].HasLog {
		t.Fatalf("failed = %+v", got.Failed)
	}

	w = do(t, h, "GET", fmt.Sprintf("/api/apps/web/deploys/%d", bad), "", withCookie(cookie))
	if w.Code != 200 {
		t.Fatalf("deploy: %d %s", w.Code, w.Body)
	}
	var d deployRecordResponse
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
		t.Fatal(err)
	}
	if d.Status != "failed" || d.Diagnosis == nil || d.Log == "" {
		t.Fatalf("deploy = %+v", d)
	}

	if w := do(t, h, "GET", fmt.Sprintf("/api/apps/other/deploys/%d", bad), "", withCookie(cookie)); w.Code != 404 {
		t.Fatalf("read web's deploy through other: %d", w.Code)
	}
	if w := do(t, h, "GET", "/api/apps/web/deploys/nope", "", withCookie(cookie)); w.Code != 400 {
		t.Fatalf("bad id: %d", w.Code)
	}
}
