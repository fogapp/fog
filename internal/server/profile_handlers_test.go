package server

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/url"
	"strings"
	"testing"

	gooidc "github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"gitea.lan/matthew/fog/internal/signin"
)

func testPNG(t *testing.T, w, h int) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := 0; x < w; x++ {
		for y := 0; y < h; y++ {
			img.Set(x, y, color.RGBA{40, 120, 200, 255})
		}
	}
	var b bytes.Buffer
	png.Encode(&b, img)
	return b.String()
}

func profileOf(t *testing.T, w interface{ Bytes() []byte }) profileView {
	t.Helper()
	var p profileView
	if err := json.Unmarshal(w.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	return p
}

// A person names themselves and sets a picture once; the app's ID token
// carries both, and the picture is served at the address it names, to the
// household's other hosts.
func TestProfileReachesEveryApp(t *testing.T) {
	t.Parallel()

	f := newIdP(t, signin.Manifest{})
	h := f.srv.Handler()
	me := []func(*http.Request){withCookie(f.operator), withOrigin("http://example.com")}

	w := do(t, h, "PATCH", "/api/people/me", `{"displayName":"  Matthew Werner  "}`, me...)
	if w.Code != http.StatusOK || profileOf(t, w.Body).DisplayName != "Matthew Werner" {
		t.Fatalf("rename: %d %s", w.Code, w.Body)
	}
	if w := do(t, h, "PUT", "/api/people/me/avatar", "<svg/>", me...); w.Code != http.StatusBadRequest {
		t.Fatalf("an SVG was taken: %d", w.Code)
	}
	w = do(t, h, "PUT", "/api/people/me/avatar", testPNG(t, 600, 400), me...)
	if w.Code != http.StatusOK {
		t.Fatalf("avatar: %d %s", w.Code, w.Body)
	}
	avatar := profileOf(t, w.Body).Avatar
	if !strings.HasPrefix(avatar, "/avatar/") {
		t.Fatalf("avatar = %q", avatar)
	}

	// The picture: public by its address, a 256px PNG, drawable same-site.
	img := do(t, h, "GET", avatar, "", onFogHost)
	if img.Code != http.StatusOK || img.Header().Get("Content-Type") != "image/png" || img.Header().Get("Cross-Origin-Resource-Policy") != "same-site" {
		t.Fatalf("serving: %d %v", img.Code, img.Header())
	}
	if cfg, err := png.DecodeConfig(img.Body); err != nil || cfg.Width != 256 || cfg.Height != 256 {
		t.Fatalf("served %v %dx%d", err, cfg.Width, cfg.Height)
	}
	etag := img.Header().Get("ETag")
	if w := do(t, h, "GET", avatar, "", onFogHost, func(r *http.Request) { r.Header.Set("If-None-Match", etag) }); w.Code != http.StatusNotModified {
		t.Fatalf("revalidation: %d", w.Code)
	}
	if w := do(t, h, "GET", "/avatar/someone-elses", "", onFogHost); w.Code != http.StatusNotFound {
		t.Fatalf("a made-up key: %d", w.Code)
	}

	c := f.idClaims(t, f.signInRP(t))
	if c["name"] != "Matthew Werner" || c["picture"] != issuerURL+avatar {
		t.Fatalf("claims: name=%v picture=%v", c["name"], c["picture"])
	}

	// A new picture keeps the address, so apps that stored it catch up.
	w = do(t, h, "PUT", "/api/people/me/avatar", testPNG(t, 64, 64), me...)
	again := profileOf(t, w.Body).Avatar
	if again == avatar || strings.Split(again, "?")[0] != strings.Split(avatar, "?")[0] {
		t.Fatalf("a new picture moved from %s to %s", avatar, again)
	}

	// Removed: the address answers 404 and the claim goes.
	if w := do(t, h, "DELETE", "/api/people/me/avatar", "", me...); w.Code != http.StatusOK || profileOf(t, w.Body).Avatar != "" {
		t.Fatalf("remove: %d %s", w.Code, w.Body)
	}
	if w := do(t, h, "GET", again, "", onFogHost); w.Code != http.StatusNotFound {
		t.Fatalf("a removed picture is still served: %d", w.Code)
	}
	if c := f.idClaims(t, f.signInRP(t)); c["picture"] != nil {
		t.Fatalf("picture after removal = %v", c["picture"])
	}
}

// An interactive sign-in stops at "Continue as" with the person signed
// in; only fog's own page can press Continue; and an app asking silently
// (prompt=none) is answered without it.
func TestSigninAsksWhoBeforeContinuing(t *testing.T) {
	t.Parallel()

	f := newIdP(t, signin.Manifest{})
	verifier := oauth2.GenerateVerifier()
	q := url.Values{"client_id": {"stream"}, "request_uri": {f.push(t, verifier, nil)}}
	stop := f.followRaw(t, issuerURL+"/oauth2/authorize?"+q.Encode())
	if stop.Path != "/continue" || stop.Query().Get("app") != "stream" {
		t.Fatalf("an interactive sign-in went to %s", stop)
	}
	// Reloading without continuing stops again: nothing was chosen.
	if again := f.followRaw(t, issuerURL+stop.Query().Get("next")); again.Path != "/continue" {
		t.Fatalf("reloading went to %s", again)
	}
	// A sibling app's page can't press it for the person.
	if res := f.pressContinue(t, stop, "https://stream."+idpDomain); res.StatusCode != http.StatusForbidden {
		t.Fatalf("continue from a sibling's page: %d", res.StatusCode)
	}
	f.continueAs(t, stop)
	cb := f.followRaw(t, issuerURL+stop.Query().Get("next"))
	if cb.Query().Get("code") == "" {
		t.Fatalf("after continuing: %s", cb)
	}
	if _, err := f.cfg.Exchange(gooidc.ClientContext(context.Background(), f.rp), cb.Query().Get("code"), oauth2.VerifierOption(verifier)); err != nil {
		t.Fatal(err)
	}
	// The request is spent: pressing Continue on it again has nothing to mark.
	if res := f.pressContinue(t, stop, issuerURL); res.StatusCode != http.StatusGone {
		t.Fatalf("continuing a spent sign-in: %d", res.StatusCode)
	}

	// Someone else in this browser now: what the first person chose
	// doesn't carry over. (Kim signed in before the request began; signing
	// in on the way would be choosing.)
	operator := f.operator
	kim := f.asKim(t)
	f.signInBrowser(t, operator)
	held := f.authorizeRaw(t, f.push(t, oauth2.GenerateVerifier(), nil))
	f.continueAs(t, held)
	f.signInBrowser(t, kim)
	if loc := f.followRaw(t, issuerURL+held.Query().Get("next")); loc.Path != "/continue" {
		t.Fatalf("another person's choice was honoured: %s", loc)
	}

	// prompt=none never stops.
	none := f.authorizeRaw(t, f.push(t, oauth2.GenerateVerifier(), url.Values{"prompt": {"none"}}))
	if none.Query().Get("code") == "" {
		t.Fatalf("a silent sign-in went to %s", none)
	}
}

func (f *idpFixture) authorizeRaw(t *testing.T, requestURI string) *url.URL {
	t.Helper()
	return f.followRaw(t, issuerURL+"/oauth2/authorize?"+url.Values{"client_id": {"stream"}, "request_uri": {requestURI}}.Encode())
}
