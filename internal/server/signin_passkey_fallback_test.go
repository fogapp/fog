package server

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"

	gooidc "github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"gitea.lan/matthew/fog/internal/catalog"
	"gitea.lan/matthew/fog/internal/identity"
	"gitea.lan/matthew/fog/internal/signin"
	"gitea.lan/matthew/fog/internal/store"
)

// An app that asks for a passkey takes the password of someone who has
// none, and says in the token that it was a password. Once they have one,
// the password alone is sent back to prove better.
func TestAPasskeyAppTakesAPasswordUntilThereIsAPasskey(t *testing.T) {
	t.Parallel()
	f := newIdP(t, signin.Manifest{Contract: signin.Contract, Redirect: "/auth/oidc/callback", Logout: "/auth/oidc/backchannel", ACR: "phr",
		Roles: []string{"admin", "member"}, Default: map[string]string{"operator": "admin", "member": "member"}})

	verifier := oauth2.GenerateVerifier()
	loc := f.authorize(t, f.push(t, verifier, nil))
	code := loc.Query().Get("code")
	if code == "" {
		t.Fatalf("with no passkey, sent to %s", loc)
	}
	ctx := gooidc.ClientContext(t.Context(), f.rp)
	tok, err := f.cfg.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		t.Fatal(err)
	}
	idt, err := f.provider.Verifier(&gooidc.Config{ClientID: "stream"}).Verify(ctx, tok.Extra("id_token").(string))
	if err != nil {
		t.Fatal(err)
	}
	var claims struct {
		ACR string `json:"acr"`
	}
	if idt.Claims(&claims); claims.ACR != identity.ACRAny {
		t.Errorf("acr = %q, want the password it was", claims.ACR)
	}

	op, _ := f.srv.store.PersonByHandle("admin")
	if _, err := f.srv.store.AddPersonCredential(op.ID, store.CredentialPasskey, "{}", "Mac"); err != nil {
		t.Fatal(err)
	}
	for name, extra := range map[string]url.Values{"as declared": nil, "asked outright": {"acr_values": {identity.ACRPhishingResistant}}} {
		loc = f.authorize(t, f.push(t, oauth2.GenerateVerifier(), extra))
		if loc.Path != "/confirm" || loc.Query().Get("with") != "passkey" {
			t.Errorf("%s: with a passkey, a password got %s", name, loc)
		}
	}
	f.confirm(t, []string{"pop", "user"})
	if loc = f.authorize(t, f.push(t, oauth2.GenerateVerifier(), nil)); !strings.HasPrefix(loc.String(), redirect) || loc.Query().Get("code") == "" {
		t.Errorf("with the passkey used, sent to %s", loc)
	}
}

// The store and setup say an app waits for a domain, and setup won't install
// it without one.
func TestAnAppThatNeedsADomainIsHeldBack(t *testing.T) {
	t.Parallel()
	s, h, c := guideServer(t)
	file := s.catalogs.Seed.(fstest.MapFS)[catalog.DefaultRemotes[0].Name+"/packs.yaml"]
	file.Data = append(file.Data, "needsDomain: [think]\n"...)
	s.catalogs.SetRemotes(catalog.DefaultRemotes[:1])
	blocked := func() bool {
		t.Helper()
		w := do(t, h, "GET", "/api/catalog", "", withCookie(c))
		if w.Code != http.StatusOK {
			t.Fatal(w.Body)
		}
		for _, e := range decode(t, w)["entries"].([]any) {
			if m := e.(map[string]any); m["needsDomain"] == true {
				why, _ := m["blocker"].(string)
				return strings.Contains(why, "needs a domain")
			}
		}
		t.Fatal("no entry needs a domain")
		return false
	}
	s.store.SetSetting(store.SettingBaseDomain, "")
	if !blocked() {
		t.Error("offered without a domain")
	}
	install := func() int {
		return do(t, h, "POST", "/api/setup/guide/install", installBody(`"ai"`, "think"), withCookie(c)).Code
	}
	if code := install(); code != http.StatusBadRequest {
		t.Errorf("setup installed it without a domain: %d", code)
	}
	s.store.SetSetting(store.SettingBaseDomain, "home.example.com")
	if blocked() {
		t.Error("held back with a domain")
	}
	if code := install(); code != http.StatusOK {
		t.Errorf("setup wouldn't install it with a domain: %d", code)
	}
}
