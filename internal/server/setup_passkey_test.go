package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"gitea.lan/matthew/fog/internal/auth"
	"gitea.lan/matthew/fog/internal/store"
)

// atFogs makes a request the way Caddy hands on one for https://fog.<domain>.
func atFogs(r *http.Request) {
	r.Host = "fog.home.example.com"
	r.Header.Set("X-Forwarded-Proto", "https")
	r.Header.Set("X-Forwarded-Host", "fog.home.example.com")
}

func proveAt(t *testing.T, s *Server, c *http.Cookie, at time.Time) {
	t.Helper()
	execSQL(t, s.store, fmt.Sprintf(`UPDATE people_sessions SET auth_time = '%s' WHERE token_digest = '%s'`,
		at.UTC().Format(time.RFC3339Nano), auth.DigestToken(c.Value)))
}

func movedCookie(w *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range w.Result().Cookies() {
		if c.Name == auth.SecureCookieName && c.Value != "" {
			return c
		}
	}
	return nil
}

// Setup moves to fog's own address signed in as it was, once, and makes the
// first passkey there on the sign-in it began with.
func TestSetupMovesToMakeItsPasskey(t *testing.T) {
	t.Parallel()
	s, h := newTestServer(t)
	httpsSetup(t, s)
	c := setup(t, h)
	move := func() string {
		t.Helper()
		w := do(t, h, "POST", "/api/setup/guide/move", "", withCookie(c))
		if w.Code != http.StatusOK {
			t.Fatalf("move: %d %s", w.Code, w.Body)
		}
		u, err := url.Parse(decode(t, w)["url"].(string))
		if err != nil || u.Scheme != "https" || u.Host != "fog.home.example.com" {
			t.Fatalf("moves to %v (%v)", u, err)
		}
		return u.RequestURI()
	}
	s.store.SetSetting(store.SettingBaseDomain, "")
	if w := do(t, h, "POST", "/api/setup/guide/move", "", withCookie(c)); w.Code != http.StatusConflict {
		t.Errorf("without a domain: %d, want 409", w.Code)
	}
	s.store.SetSetting(store.SettingBaseDomain, "home.example.com")
	if w := do(t, h, "POST", "/api/setup/guide/move", ""); w.Code != http.StatusUnauthorized {
		t.Errorf("signed out: %d, want 401", w.Code)
	}

	// Setup began forty minutes ago.
	proveAt(t, s, c, time.Now().Add(-40*time.Minute))
	path := move()
	w := do(t, h, "GET", path, "", atFogs)
	there := movedCookie(w)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/setup" || there == nil {
		t.Fatalf("arriving: %d to %q with %v", w.Code, w.Header().Get("Location"), w.Body)
	}
	if movedCookie(do(t, h, "GET", path, "", atFogs)) != nil {
		t.Error("the address worked twice")
	}
	begin := func(c *http.Cookie) *httptest.ResponseRecorder {
		return do(t, h, "POST", "/api/people/me/passkeys/begin", "", withCookie(c), atFogs, withOrigin("https://fog.home.example.com"))
	}
	if w := begin(there); w.Code != http.StatusOK {
		t.Fatalf("the first passkey: %d %s", w.Code, w.Body)
	}
	refused := func(why string) {
		t.Helper()
		if w := begin(there); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "reauth_required") {
			t.Errorf("%s: %d %s, want to be asked to confirm", why, w.Code, w.Body)
		}
	}

	// Moving is not a fresh proof.
	proveAt(t, s, c, time.Now().Add(-3*time.Hour))
	old := movedCookie(do(t, h, "GET", move(), "", atFogs))
	if old == nil {
		t.Fatal("the second move didn't sign in")
	}
	there, old = old, there
	refused("setup left for three hours")
	there = old

	// Only the first one.
	op, _ := s.store.PersonByHandle("admin")
	id, err := s.store.AddPersonCredential(op.ID, store.CredentialPasskey, "{}", "k")
	if err != nil {
		t.Fatal(err)
	}
	refused("a second passkey")
	execSQL(t, s.store, fmt.Sprintf(`DELETE FROM people_credentials WHERE id = %d`, id))

	// And only while setup is open, for either half.
	left := move()
	if w := do(t, h, "POST", "/api/setup/guide/finish", "", withCookie(c)); w.Code != http.StatusOK {
		t.Fatal(w.Body)
	}
	refused("setup finished")
	if movedCookie(do(t, h, "GET", left, "", atFogs)) != nil {
		t.Error("an address from before setup finished still signs in")
	}
	if w := do(t, h, "POST", "/api/setup/guide/move", "", withCookie(c)); w.Code != http.StatusConflict {
		t.Errorf("moving once finished: %d, want 409", w.Code)
	}
}
