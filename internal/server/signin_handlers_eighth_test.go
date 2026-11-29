package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"gitea.lan/matthew/fog/internal/auth"
	"gitea.lan/matthew/fog/internal/store"
)

// The attack (eighth review, 6): grants for one link filled the table, and
// then no link got one. Each link holds at most its own share, its oldest
// replaced.
func TestShareGrantsAreBoundedPerLink(t *testing.T) {

	srv, _ := newTestServer(t)
	a, _ := srv.store.CreateFileShare(auth.DigestToken("a"), "A", "", mustHash(t, "the real share password"), 0)
	b, _ := srv.store.CreateFileShare(auth.DigestToken("b"), "B", "", mustHash(t, "the real share password"), 0)
	a, _ = srv.store.FileShareByID(a.ID)
	b, _ = srv.store.FileShareByID(b.ID)
	grant := func(sh *store.FileShare) *http.Cookie {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/s/x", nil)
		r.SetPathValue("token", "x")
		srv.grantShare(w, r, sh)
		for _, c := range w.Result().Cookies() {
			return c
		}
		return nil
	}
	held := func(sh *store.FileShare, c *http.Cookie) bool {
		r := httptest.NewRequest("GET", "/s/x", nil)
		r.AddCookie(c)
		return srv.shareGranted(r, sh)
	}
	first := grant(a)
	var last *http.Cookie
	for range maxShareGrants + 50 {
		last = grant(a)
	}
	if n := len(srv.signinLimits().shareGrants.m[a.ID]); n > maxShareGrants {
		t.Fatalf("link A holds %d grants", n)
	}
	if held(a, first) || !held(a, last) {
		t.Fatal("the oldest grant wasn't the one replaced")
	}
	if c := grant(b); c == nil || !held(b, c) {
		t.Fatal("another link got no grant")
	}
}
