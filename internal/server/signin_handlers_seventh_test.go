package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"gitea.lan/matthew/fog/internal/auth"
	"gitea.lan/matthew/fog/internal/signin"
	"gitea.lan/matthew/fog/internal/store"
)

func bearerOf(tok string) func(*http.Request) {
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+tok) }
}

// The attack (seventh review, 5 and 6): the share lock was the link's, so
// a stranger's guesses locked out everyone holding the link (and
// dismissing it lasted one guess); and every request re-hashed the
// password, so parallel downloads got 429. Now guessing locks out the
// guesser's address alone, and a right password earns a cookie that skips
// the hash.
func TestShareGuessesLockOutTheGuesserNotTheLink(t *testing.T) {
	srv, h := newTestServer(t)
	op := setup(t, h)
	if c := do(t, h, "POST", "/api/files/shares", `{"path":"x","days":1,"password":"short"}`, withCookie(op)).Code; c != http.StatusBadRequest {
		t.Fatalf("a 5-character share password: %d", c)
	}
	sh, err := srv.store.CreateFileShare(auth.DigestToken("share-token"), "Photos/2026", "", mustHash(t, "the real share password"), 0)
	if err != nil {
		t.Fatal(err)
	}
	sh, _ = srv.store.FileShareByID(sh.ID)
	try := func(addr, pw string, opts ...func(*http.Request)) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/s/share-token", nil)
		r.SetPathValue("token", "share-token")
		r.RemoteAddr = addr + ":1"
		if pw != "" {
			r.SetBasicAuth("", pw)
		}
		for _, o := range opts {
			o(r)
		}
		srv.sharePasswordOK(w, r, sh)
		return w
	}
	for i := range shareFailures {
		if c := try("203.0.113.9", fmt.Sprintf("guess-%d", i)).Code; c != http.StatusUnauthorized {
			t.Fatalf("guess %d: %d", i, c)
		}
	}
	if c := try("203.0.113.9", "guess").Code; c != http.StatusTooManyRequests {
		t.Fatalf("the guesser past its budget for the link: %d", c)
	}
	// Whoever holds the link and its password still gets in.
	w := try("192.168.1.20", "the real share password")
	if w.Code != http.StatusOK {
		t.Fatalf("the link's holder beside a guesser: %d", w.Code)
	}
	// A guesser at it all day is locked out — the address, not the link.
	l := srv.signinLimits()
	for i := range shareStrikes {
		l.shareStrikes.Allow("203.0.113.9")
		_ = i
	}
	if c := try("203.0.113.9", "the real share password").Code; c != http.StatusLocked {
		t.Fatalf("a day's guesser: %d", c)
	}
	if c := try("192.168.1.21", "the real share password").Code; c != http.StatusOK {
		t.Fatalf("the link for everyone else: %d", c)
	}
	// The right password's cookie skips the hash: with the share links'
	// part of the line full, the holder's next requests still go through.
	var grant *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == shareCookieName(sh) {
			grant = c
		}
	}
	if grant == nil || grant.Path != "/s/share-token" || !grant.HttpOnly {
		t.Fatalf("no share cookie: %v", w.Result().Cookies())
	}
	release, _ := auth.HoldLine(auth.Caller{Pool: auth.PoolShare}, 9)
	for range 5 {
		if c := try("192.168.1.20", "", withCookie(grant)).Code; c != http.StatusOK {
			release()
			t.Fatalf("a download with the share cookie while the line is full: %d", c)
		}
	}
	release()
	// A link guessed at all day tells the operator.
	for i := range shareAlarm + 1 {
		try(fmt.Sprintf("198.51.%d.%d", i/250, i%250+1), "wrong")
	}
	found := false
	list, _ := srv.store.ActiveNotices()
	for _, n := range list {
		found = found || n.Kind == shareAlarmKind
	}
	if !found {
		t.Fatal("the operator was not told")
	}
}

// The attack (seventh review, 7): a sibling app pointed images at
// /oauth2/authorize and spent the person's 120-a-minute budget. Only a
// top-level page load is charged; anything else is refused uncharged.
func TestSubresourcesCantSpendAuthorize(t *testing.T) {
	t.Parallel()

	f := newIdP(t, signin.Manifest{})
	h := f.srv.Handler()
	op, _ := f.srv.store.PersonByHandle("admin")
	as := func(dest string) int {
		return do(t, h, "GET", "/oauth2/authorize?client_id=stream", "", withCookie(f.operator), func(r *http.Request) {
			r.Header.Set("Sec-Fetch-Site", "same-site")
			r.Header.Set("Sec-Fetch-Mode", map[bool]string{true: "navigate", false: "no-cors"}[dest == "document"])
			r.Header.Set("Sec-Fetch-Dest", dest)
		}).Code
	}
	for range 200 {
		if c := as("image"); c != http.StatusBadRequest {
			t.Fatalf("an image pointed at authorize: %d", c)
		}
	}
	if f.srv.appAPILimiter.Exhausted("authorize:person:" + strconv.FormatInt(op.ID, 10)) {
		t.Fatal("subresources spent the person's authorize budget")
	}
	if c := as("document"); c == http.StatusTooManyRequests {
		t.Fatalf("the person's own sign-in after the images: %d", c)
	}
	_ = store.SessionDevice
}

// fog once minted sessions for chat's devices: a browser's chat credential
// and a native client's token. Chat signs its own devices in now, and what
// is left of those sessions in fog's table is no one, as a cookie or as a
// bearer, whatever name carries it.
func TestARetiredChatSessionIsNoOne(t *testing.T) {
	t.Parallel()

	srv, h := newTestServer(t)
	op := setup(t, h)
	me, _ := srv.store.PersonByHandle("admin")
	for _, issued := range []string{store.SessionDevice, store.SessionChat, store.SessionChatHost} {
		tok := "retired-" + issued + "-0123456789abcdef0123456789abcdef"
		if _, err := srv.store.CreatePersonSession(me.ID, 0, auth.DigestToken(tok), "web", time.Hour, "", "", nil); err != nil {
			t.Fatal(err)
		}
		execSQL(t, srv.store, fmt.Sprintf(`UPDATE people_sessions SET issued_as = '%s' WHERE token_digest = '%s'`, issued, auth.DigestToken(tok)))
		for _, name := range []string{"fog_session", "__Host-fog_session", "fog_chat", "__Host-fog_chat"} {
			if c := do(t, h, "GET", "/api/people/me", "", withCookie(&http.Cookie{Name: name, Value: tok})).Code; c == http.StatusOK {
				t.Errorf("a session issued as %s signed in as the cookie %s", issued, name)
			}
		}
		if c := do(t, h, "GET", "/api/people/me", "", bearerOf(tok)).Code; c == http.StatusOK {
			t.Errorf("a session issued as %s signed in as a bearer", issued)
		}
	}
	if c := do(t, h, "GET", "/api/people/me", "", withCookie(op)).Code; c != http.StatusOK {
		t.Fatalf("the browser's own session: %d", c)
	}
}
