package server

import (
	"crypto/ed25519"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"

	"gitea.lan/matthew/fog/internal/fed"
	"gitea.lan/matthew/fog/internal/identity"
	"gitea.lan/matthew/fog/internal/oidc"
	"gitea.lan/matthew/fog/internal/signin"
	"gitea.lan/matthew/fog/internal/store"
	"gitea.lan/matthew/fog/internal/vault"
)

const legacyInstanceID = "01JV1CT1M0000000000000000A"

// makeLegacy gives the fixture's fog an identity from before key-bound
// instance IDs, as one installed then would have.
func (f *idpFixture) makeLegacy(t *testing.T) {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(nil)
	if err := (vault.Secrets{Store: f.srv.store, Vault: f.srv.vault}).Put(0, fed.SecretIdentityKey, base64.StdEncoding.EncodeToString(priv.Seed())); err != nil {
		t.Fatal(err)
	}
	if err := f.srv.store.SetFedIdentity(legacyInstanceID, base64.StdEncoding.EncodeToString(pub)); err != nil {
		t.Fatal(err)
	}
	if !f.srv.fed.LegacyIdentity() {
		t.Fatal("the fixture's identity is not legacy")
	}
}

func (f *idpFixture) renew(t *testing.T, breakPairings bool) (int, string) {
	t.Helper()
	w := do(t, f.srv.Handler(), "POST", "/api/federation/identity/renew", fmt.Sprintf(`{"breakPairings":%v}`, breakPairings), withCookie(f.operator))
	return w.Code, w.Body.String()
}

// Every sign-in app knows each person by a sub that carries this fog's
// instance ID, so renewing it is never quiet about them: the first press
// names them, and done, the Inbox says so again.
func TestRenewingNamesTheSigninApps(t *testing.T) {
	t.Parallel()

	f := newIdP(t, signin.Manifest{})
	f.makeLegacy(t)

	status, body := f.renew(t, false)
	if status != http.StatusConflict || !strings.Contains(body, `"signinApps":["stream"]`) || !strings.Contains(body, "fog-client") {
		t.Fatalf("renewing with a sign-in app, unconfirmed: %d %s", status, body)
	}
	if !f.srv.fed.LegacyIdentity() {
		t.Fatal("the refused renewal changed the identity")
	}
	if status, body := f.renew(t, true); status != http.StatusOK {
		t.Fatalf("renewing: %d %s", status, body)
	}
	found := false
	notices, _ := f.srv.store.ActiveNotices()
	for _, n := range notices {
		found = found || (n.Kind == "fed-identity-renewed" && strings.Contains(n.Body, "stream") && !strings.Contains(n.Body, "pair again"))
	}
	if !found {
		t.Fatal("the renewal left no notice naming the sign-in app (or asked to pair again with no household)")
	}
	retired, err := f.srv.store.RetiredInstanceIDs()
	if err != nil || len(retired) != 1 || retired[0] != legacyInstanceID {
		t.Fatalf("retired = %v, %v", retired, err)
	}
}

// After a renewal the person's sub changes with the instance ID, and the ID
// token names the one they had, so an app that linked it finds them again.
func TestIDTokenNamesTheSubBeforeARenewal(t *testing.T) {
	t.Parallel()

	f := newIdP(t, signin.Manifest{})
	f.makeLegacy(t)
	before := f.idClaims(t, f.signInRP(t))
	if _, ok := before[oidc.ClaimPreviousSubjects]; ok {
		t.Fatalf("a fog never renewed claims a previous sub: %v", before)
	}
	if status, body := f.renew(t, true); status != http.StatusOK {
		t.Fatalf("renewing: %d %s", status, body)
	}

	after := f.idClaims(t, f.signInRP(t))
	inst := mustIdentity(t, f.srv).InstanceID
	op, _ := f.srv.store.PersonByHandle("admin")
	if after["sub"] != identity.Address(inst, op.UID) || after["sub"] == before["sub"] {
		t.Fatalf("sub after renewal = %v (before %v)", after["sub"], before["sub"])
	}
	prev, _ := after[oidc.ClaimPreviousSubjects].([]any)
	if len(prev) != 1 || prev[0] != before["sub"] {
		t.Fatalf("%s = %v, want [%v]", oidc.ClaimPreviousSubjects, after[oidc.ClaimPreviousSubjects], before["sub"])
	}

}

// A logout by subject alone reaches the person under every sub an app may
// still hold for them: one that hasn't seen them since a renewal knows only
// the old one.
func TestSubjectLogoutNamesTheSubBeforeARenewal(t *testing.T) {
	t.Parallel()

	f := newIdP(t, signin.Manifest{})
	f.makeLegacy(t)
	app := &appBackchannel{}
	f.receiveLogouts(t, app)
	kim := addMember(t, f.srv, "kim")
	f.srv.store.PutSigninPolicy(store.SigninPolicy{AppID: f.app.ID, Audience: "household"})
	if status, body := f.renew(t, true); status != http.StatusOK {
		t.Fatalf("renewing: %d %s", status, body)
	}
	f.browser.Jar, _ = cookiejar.New(nil)
	f.signInBrowser(t, kim)
	f.signInRP(t)

	p, _ := f.srv.store.PersonByHandle("kim")
	if err := f.srv.store.UpdatePerson(p.ID, p.DisplayName, p.Role, store.PersonStatusSuspended); err != nil {
		t.Fatal(err)
	}
	subs := map[string]bool{}
	jtis := map[string]bool{}
	for _, c := range f.deliver(app) {
		if c["sid"] == nil && c["sub"] != nil {
			subs[c["sub"].(string)] = true
		}
		jtis[fmt.Sprint(c["jti"])] = true
	}
	inst := mustIdentity(t, f.srv).InstanceID
	if !subs[identity.Address(inst, p.UID)] || !subs[identity.Address(legacyInstanceID, p.UID)] || len(subs) != 2 {
		t.Fatalf("logout by subject named %v", subs)
	}
	if len(jtis) != len(app.got) {
		t.Fatalf("logout tokens shared a jti: %v", app.got)
	}
}
