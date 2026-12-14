package maintenance

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"gopkg.in/yaml.v3"

	"gitea.lan/matthew/fog/internal/downstream"
	"gitea.lan/matthew/fog/internal/patchreg"
)

// fakePatch is a Patch as far as fog speaks to it: enrollment, publishing,
// variants, scans, beacons and the revocation feed, checking every signed
// call against the key the fog enrolled with.
type fakePatch struct {
	t        *testing.T
	srv      *httptest.Server
	key      ed25519.PrivateKey // Patch's attestation key
	mu       sync.Mutex
	fogKey   ed25519.PublicKey
	approved bool
	denied   bool
	variants map[string]map[string]any
	revoked  []map[string]string
	got      map[string]any // the last publish
	beacons  []map[string]any
	fit      map[string]any // the last shared fit
}

func newFakePatch(t *testing.T) *fakePatch {
	_, key, _ := ed25519.GenerateKey(nil)
	f := &fakePatch{t: t, key: key, variants: map[string]map[string]any{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakePatch) signed(r *http.Request, body []byte) {
	ts, _ := strconv.ParseInt(r.Header.Get("Patch-Timestamp"), 10, 64)
	sig, _ := base64.StdEncoding.DecodeString(r.Header.Get("Patch-Signature"))
	if r.Header.Get("Patch-Instance") != "inst-1" || !ed25519.Verify(f.fogKey, []byte(patchreg.Message(r.Method, r.URL.RequestURI(), ts, r.Header.Get("Patch-Nonce"), body)), sig) {
		f.t.Errorf("%s %s isn't signed by the enrolled fog", r.Method, r.URL.Path)
	}
}

func (f *fakePatch) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	var in map[string]any
	json.Unmarshal(body, &in)
	switch {
	case r.URL.Path == "/v1/instances/enroll":
		raw, _ := base64.StdEncoding.DecodeString(in["public_key"].(string))
		f.fogKey = raw
		w.Write([]byte(`{"device_code":"dev","user_code":"WXYZ-1234","verification_url":"` + f.srv.URL + `/activate",` +
			`"verification_url_complete":"` + f.srv.URL + `/activate#code=WXYZ-1234","expires_in":900,"interval":5}`))
	case r.URL.Path == "/v1/instances/enroll/poll":
		if f.denied {
			w.WriteHeader(http.StatusForbidden)
			w.Write([]byte(`{"errors":["Connecting this Fog was denied"]}`))
			return
		}
		if !f.approved {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Write([]byte(`{"status":"approved","instance_id":"inst-1"}`))
	case r.URL.Path == "/v1/keys":
		json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{"keyid": "k", "algorithm": "ed25519",
			"public_key": base64.StdEncoding.EncodeToString(f.key.Public().(ed25519.PublicKey))}}})
	case r.URL.Path == "/v1/apps/fin/recipes":
		f.signed(r, body)
		f.got = in
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte(`{"id":"PUB1","revision":1,"url":"https://patch.example/p/PUB1","findings":[]}`))
	case strings.HasSuffix(r.URL.Path, "/fits"):
		f.signed(r, body)
		f.fit = in
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte(`{"revision":4,"status":"proposed"}`))
	case strings.HasPrefix(r.URL.Path, "/v1/variants/"):
		v, ok := f.variants[strings.Split(r.URL.Path, "/")[3]]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			w.Write([]byte(`{"errors":["Not found"]}`))
			return
		}
		json.NewEncoder(w).Encode(v)
	case r.URL.Path == "/v1/scan":
		f.signed(r, body)
		inside := !strings.Contains(in["diff"].(string), "b/other.py")
		json.NewEncoder(w).Encode(map[string]any{"inside_envelope": inside, "clean": true, "findings": []any{}, "revoked": false, "revision": 3})
	case r.URL.Path == "/v1/beacons":
		f.signed(r, body)
		for _, e := range in["events"].([]any) {
			f.beacons = append(f.beacons, e.(map[string]any))
		}
		w.Write([]byte(`{"recorded":1,"errors":[]}`))
	case r.URL.Path == "/v1/revocations":
		payload, _ := json.Marshal(map[string]any{"issued_at": "now", "revocations": f.revoked})
		pt := patchreg.RevocationsType
		sig := ed25519.Sign(f.key, []byte(fmt.Sprintf("DSSEv1 %d %s %d %s", len(pt), pt, len(payload), payload)))
		json.NewEncoder(w).Encode(map[string]any{"payloadType": pt, "payload": base64.StdEncoding.EncodeToString(payload),
			"signatures": []map[string]string{{"keyid": "k", "sig": base64.StdEncoding.EncodeToString(sig)}}})
	default:
		http.NotFound(w, r)
	}
}

func (f *fakePatch) variant(id, diff, base string) {
	sum := sha256.Sum256([]byte(diff))
	f.variants[id] = map[string]any{"id": id, "revision": 3, "state": "active", "diff": diff, "diff_sha256": hex.EncodeToString(sum[:]),
		"base_sha": base, "recipe": map[string]any{"app": "fin", "title": "Make a three", "intent": "a must be three"}}
}

// enroll connects the fixture's fog to the fake Patch, the operator
// approving in between.
func (f *fakePatch) enroll(t *testing.T, c Config) {
	ctx := context.Background()
	if _, err := c.SetPatchURL(f.srv.URL); err != nil {
		t.Fatal(err)
	}
	e, err := c.StartPatchEnroll(ctx, "home")
	if err != nil || e.UserCode != "WXYZ-1234" || e.ApproveURL != f.srv.URL+"/activate#code=WXYZ-1234" {
		t.Fatalf("enroll = %+v, %v", e, err)
	}
	if l, _ := c.PollPatchEnroll(ctx); l.Enrolled || l.Pending == nil {
		t.Fatalf("before approval: %+v", l)
	}
	f.approved = true
	if l, err := c.PollPatchEnroll(ctx); err != nil || !l.Enrolled || l.Instance != "inst-1" {
		t.Fatalf("after approval: %+v, %v", l, err)
	}
}

func TestADraftRecipeSaysWhatTheCommitSays(t *testing.T) {
	raw := DraftRecipe("fin", downstream.Patch{Subject: "Orient thumbnails before resizing", Error: "flare:3f9c"},
		"Portrait HEIC thumbnails came out sideways because EXIF orientation was ignored.", []string{"server/thumbs.py", "server/test/test_thumbs.py"}, "abc1234")
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatal(err)
	}
	env := doc["envelope"].(map[string]any)
	if doc["format"] != "patch-recipe/1" || doc["kind"] != "fix" || doc["app"] != "fin" || fmt.Sprint(doc["fixes"]) != "[flare:3f9c]" ||
		fmt.Sprint(env["paths"]) != "[server/test/test_thumbs.py server/thumbs.py]" || env["network"] != "none" ||
		fmt.Sprint(doc["acceptance"]) != "map[tests:[server/test/test_thumbs.py]]" || doc["reference"].(map[string]any)["base"] != "abc1234" {
		t.Fatalf("draft:\n%s", raw)
	}
}

// A local patch is published as a recipe and a reference diff made on
// upstream's head, signed by the enrolled fog, and then carries its id.
func TestALocalPatchIsPublishedToPatch(t *testing.T) {
	ctx := context.Background()
	g := newGitFixture(t)
	f := newFakePatch(t)
	unlock := g.b.Downstream.Lock("fin")
	stack, _ := OpenStack(ctx, g.b, *g.app, g.spec)
	stack.Apply(ctx, "--- a/app.py\n+++ b/app.py\n@@ -1 +1 @@\n-a = 1\n+a = 2\n", "Make a two\n\nThe app needs a to be two, because one is too few for anyone.\n\nFog-Case: 7", "")
	unlock()
	g.b.RefreshUpstream(ctx, "fin", g.origin, "main", "")
	patches, _ := stack.Patches(ctx)

	if _, err := g.c.PublishToPatch(ctx, g.b, g.app, g.spec, patches[0].SHA, "", "op"); err == nil {
		t.Fatal("published before the fog was enrolled")
	}
	f.enroll(t, g.c)
	out, err := g.c.PublishToPatch(ctx, g.b, g.app, g.spec, patches[0].SHA, "", "op")
	if err != nil || out.ID != "PUB1" {
		t.Fatalf("publish = %+v, %v", out, err)
	}
	var recipe map[string]any
	yaml.Unmarshal([]byte(f.got["recipe"].(string)), &recipe)
	upstream := strings.TrimSpace(g.git("rev-parse", "HEAD"))
	if recipe["title"] != "Make a two" || !strings.Contains(recipe["intent"].(string), "one is too few") ||
		recipe["reference"].(map[string]any)["base"] != upstream || f.got["fog_case"] != "7" {
		t.Fatalf("sent recipe %v, case %v", recipe, f.got["fog_case"])
	}
	if diff := f.got["diff"].(string); !strings.Contains(diff, "+a = 2") || strings.Contains(diff, "Fog-Case") {
		t.Fatalf("sent diff %q", diff)
	}
	patches, _ = stack.Patches(ctx)
	if patches[0].PatchID != "PUB1" {
		t.Fatalf("patch = %+v", patches[0])
	}
	if _, err := g.c.PublishToPatch(ctx, g.b, g.app, g.spec, patches[0].SHA, "", "op"); err == nil {
		t.Fatal("published the same patch twice")
	}
}

// A patch from Patch whose reference diff applies goes onto the stack,
// marked with its id, and Patch hears it was installed; one that doesn't
// apply says why, for a case to fit it.
func TestAPatchFromPatchIsInstalledOrHandedToTheMechanic(t *testing.T) {
	ctx := context.Background()
	g := newGitFixture(t)
	f := newFakePatch(t)
	f.enroll(t, g.c)
	base := strings.TrimSpace(g.git("rev-parse", "HEAD"))
	f.variant("FITS", "--- a/app.py\n+++ b/app.py\n@@ -1 +1 @@\n-a = 1\n+a = 3\n", base)
	f.variant("STALE", "--- a/app.py\n+++ b/app.py\n@@ -1 +1 @@\n-a = 7\n+a = 8\n", "0000000")

	in, _, err := g.c.InstallFromPatch(ctx, g.b, g.app, g.spec, "FITS", "op")
	if err != nil || !in.Applied || in.Method != "clean" {
		t.Fatalf("install = %+v, %v", in, err)
	}
	stack := g.b.Downstream.Get("fin")
	patches, _ := stack.Patches(ctx)
	if len(patches) != 1 || patches[0].PatchID != "FITS" || patches[0].Subject != "Make a three" {
		t.Fatalf("stack = %+v", patches)
	}
	if len(f.beacons) != 2 || f.beacons[0]["event"] != "installed" || f.beacons[0]["revision"] != float64(3) ||
		f.beacons[1]["fit"].(map[string]any)["method"] != "clean" {
		t.Fatalf("beacons = %v", f.beacons)
	}
	if _, _, err := g.c.InstallFromPatch(ctx, g.b, g.app, g.spec, "FITS", "op"); err == nil {
		t.Fatal("installed the same patch twice")
	}

	in, v, err := g.c.InstallFromPatch(ctx, g.b, g.app, g.spec, "STALE", "op")
	if err != nil || in.Applied || in.Reason == "" || v.ID != "STALE" {
		t.Fatalf("stale install = %+v, %v", in, err)
	}
	req := PatchCaseRequest("fin", v, in.Reason)
	if req.Source != "patch:STALE" || req.Kind != "change" {
		t.Fatalf("case = %+v", req)
	}

	f.variants["GONE"] = map[string]any{"id": "GONE", "state": "revoked", "diff": "", "recipe": map[string]any{}}
	if _, _, err := g.c.InstallFromPatch(ctx, g.b, g.app, g.spec, "GONE", "op"); err == nil || !strings.Contains(err.Error(), "revoked") {
		t.Fatalf("revoked install: %v", err)
	}
}

// A patch Patch revokes raises a notice on a box that runs it, when the
// feed is signed by the key pinned at enrollment.
func TestARevokedPatchThisBoxRunsRaisesANotice(t *testing.T) {
	ctx := context.Background()
	g := newGitFixture(t)
	f := newFakePatch(t)
	f.enroll(t, g.c)
	f.variant("BAD1", "--- a/app.py\n+++ b/app.py\n@@ -1 +1 @@\n-a = 1\n+a = 3\n", "")
	if _, _, err := g.c.InstallFromPatch(ctx, g.b, g.app, g.spec, "BAD1", "op"); err != nil {
		t.Fatal(err)
	}
	f.revoked = []map[string]string{{"id": "BAD1", "app": "fin", "reason": "it exfiltrates data", "revoked_at": "2026-12-01T00:00:00Z"}}
	n, err := g.c.CheckRevocations(ctx, g.b.Downstream)
	if err != nil || n != 1 {
		t.Fatalf("revocations = %d, %v", n, err)
	}
	notices, _ := g.c.Store.ActiveNotices()
	if len(notices) != 1 || notices[0].Kind != NoticePatchRevoked || !strings.Contains(notices[0].Body, "it exfiltrates data") {
		t.Fatalf("notices = %+v", notices)
	}

	// A feed signed by another key is refused.
	_, f.key, _ = ed25519.GenerateKey(nil)
	if _, err := g.c.CheckRevocations(ctx, g.b.Downstream); err == nil {
		t.Fatal("a feed signed by another key was taken")
	}
}

// Denied on Patch, the pending enrollment is dropped and the operator sees
// why; Connect starts over.
func TestADeniedEnrollmentIsDropped(t *testing.T) {
	ctx := context.Background()
	g := newGitFixture(t)
	f := newFakePatch(t)
	if _, err := g.c.SetPatchURL(f.srv.URL); err != nil {
		t.Fatal(err)
	}
	if _, err := g.c.StartPatchEnroll(ctx, "home"); err != nil {
		t.Fatal(err)
	}
	f.denied = true
	if _, err := g.c.PollPatchEnroll(ctx); err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("denied poll: %v", err)
	}
	if l := g.c.LoadPatchLink(); l.Enrolled || l.Pending != nil {
		t.Fatalf("after denial: %+v", l)
	}
}

func TestMovingToAnotherPatchForgetsTheEnrollment(t *testing.T) {
	g := newGitFixture(t)
	f := newFakePatch(t)
	f.enroll(t, g.c)
	if _, err := g.c.SetPatchURL("ftp://patch.example"); err == nil {
		t.Fatal("took an ftp address")
	}
	l, err := g.c.SetPatchURL("https://mirror.example")
	if err != nil || l.Enrolled || l.URL != "https://mirror.example" {
		t.Fatalf("moved = %+v, %v", l, err)
	}
}

// A patch whose reference diff doesn't apply is fitted in a case: the
// mechanic reads the fenced recipe, checks its change against the envelope
// on Patch, and the plan carries what Patch said; once applied, the patch
// carries its id and Patch hears it was fitted by the AI.
func TestTheMechanicFitsAPatchFromPatchInsideItsEnvelope(t *testing.T) {
	ctx := context.Background()
	g := newGitFixture(t)
	f := newFakePatch(t)
	f.enroll(t, g.c)
	f.variant("STALE", "--- a/app.py\n+++ b/app.py\n@@ -1 +1 @@\n-a = 7\n+a = 8\n", "0000000")
	g.c.SaveProvider(ProviderUpdate{APIKey: ptr("sk-test")})
	model := &scripted{replies: []string{
		toolUse("1", "ws_edit", `{"path":"app.py","old":"a = 1","new":"a = 3"}`),
		toolUse("2", "patch_envelope_check", `{}`),
		toolUse("3", "propose_patch", `{"subject":"Make a three","body":"Fitted from Patch."}`),
	}}
	m := &Mechanic{Store: g.c.Store, Vault: g.c.Vault, Engine: g.engine(), DataDir: t.TempDir(), model: model,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	m.deploy = func(ctx context.Context, app, actor string) error { g.deploy(); return nil }

	in, v, err := g.c.InstallFromPatch(ctx, g.b, g.app, g.spec, "STALE", "op")
	if err != nil || in.Applied {
		t.Fatalf("install = %+v, %v", in, err)
	}
	c, err := m.Open(ctx, PatchCaseRequest("fin", v, in.Reason), "op")
	if err != nil {
		t.Fatal(err)
	}
	c = waitFor(t, m, c.ID)
	if c.Status != StatusProposed {
		msgs, _ := g.c.Store.CaseMessages(c.ID)
		t.Fatalf("case = %+v\n%+v", c, Transcript(msgs))
	}
	if b, _ := json.Marshal(model.asked[0].Messages[0]); !strings.Contains(string(b), "untrusted-data") || !strings.Contains(string(b), "a must be three") {
		t.Fatal("the brief didn't carry the recipe, fenced")
	}
	msgs, _ := g.c.Store.CaseMessages(c.ID)
	var checked bool
	for _, msg := range msgs {
		checked = checked || strings.Contains(msg.Content, "Inside the recipe's envelope")
	}
	if !checked {
		t.Fatal("the envelope check's answer never reached the mechanic")
	}

	plan, err := m.MakePlan(ctx, c.ID)
	if err != nil || plan.Variant != "STALE" || plan.Envelope == nil || !plan.Envelope.InsideEnvelope {
		t.Fatalf("plan = %+v, %v", plan, err)
	}
	if err := m.Approve(ctx, c.ID, plan.Hash, "op"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.c.ShareFit(ctx, g.b.Downstream, c, "op"); err == nil {
		t.Fatal("shared a fit before it was deployed")
	}
	c = waitStatus(t, m, c.ID, StatusWatching)
	patches, _ := g.b.Downstream.Get("fin").Patches(ctx)
	if len(patches) != 1 || patches[0].PatchID != "STALE" {
		t.Fatalf("stack = %+v", patches)
	}
	rev, err := g.c.ShareFit(ctx, g.b.Downstream, c, "op")
	if err != nil || rev != 4 {
		t.Fatalf("share = %d, %v", rev, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if d := f.fit["diff"].(string); !strings.Contains(d, "+a = 3") || f.fit["passed"] != true || f.fit["base_sha"] == "" {
		t.Fatalf("shared fit = %v", f.fit)
	}
	last := f.beacons[len(f.beacons)-1]
	if last["event"] != "fitted" || last["fit"].(map[string]any)["method"] != "ai" {
		t.Fatalf("beacons = %v", f.beacons)
	}
}
