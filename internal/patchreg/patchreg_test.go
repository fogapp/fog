package patchreg

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

// verify checks a signed request the way Patch does (Registry::Signature).
func verify(t *testing.T, r *http.Request, pub ed25519.PublicKey, body []byte) {
	t.Helper()
	ts, _ := strconv.ParseInt(r.Header.Get("Patch-Timestamp"), 10, 64)
	sig, _ := base64.StdEncoding.DecodeString(r.Header.Get("Patch-Signature"))
	nonce := r.Header.Get("Patch-Nonce")
	if len(nonce) < 16 || len(nonce) > 64 || strings.Trim(nonce, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_") != "" {
		t.Fatalf("nonce %q", nonce)
	}
	if !ed25519.Verify(pub, []byte(Message(r.Method, r.URL.RequestURI(), ts, nonce, body)), sig) {
		t.Fatalf("the signature on %s %s doesn't verify", r.Method, r.URL.RequestURI())
	}
}

func TestSignedCallsCarryAFreshNonceAndASignaturePatchAccepts(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	nonces := map[string]bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		verify(t, r, pub, body)
		if r.Header.Get("Patch-Instance") != "inst-1" || nonces[r.Header.Get("Patch-Nonce")] {
			t.Fatalf("headers %v", r.Header)
		}
		nonces[r.Header.Get("Patch-Nonce")] = true
		w.Write([]byte(`{"inside_envelope":true,"clean":true,"findings":[],"revoked":false,"revision":2}`))
	}))
	defer srv.Close()
	c := &Client{Base: srv.URL + "/", Instance: "inst-1", Key: key}
	for range 2 {
		s, err := c.Scan(context.Background(), "P1", "diff")
		if err != nil || !s.InsideEnvelope || s.Revision != 2 {
			t.Fatalf("scan = %+v, %v", s, err)
		}
	}
	if len(nonces) != 2 {
		t.Fatal("two calls shared a nonce")
	}
	if _, err := (&Client{Base: srv.URL}).Scan(context.Background(), "P1", "diff"); !errors.Is(err, ErrNotEnrolled) {
		t.Fatalf("unenrolled scan: %v", err)
	}
}

func TestEnrollmentWaitsForTheOperator(t *testing.T) {
	approved := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/instances/enroll":
			var in map[string]string
			json.NewDecoder(r.Body).Decode(&in)
			if in["name"] != "home" || in["public_key"] == "" {
				t.Fatalf("enroll %v", in)
			}
			w.WriteHeader(http.StatusCreated)
			w.Write([]byte(`{"device_code":"dev","user_code":"ABCD-EFGH","verification_url":"https://patch.example/activate",` +
				`"verification_url_complete":"https://patch.example/activate#code=ABCD-EFGH","expires_in":900,"interval":5}`))
		case "/v1/instances/enroll/poll":
			if !approved {
				w.WriteHeader(http.StatusAccepted)
				w.Write([]byte(`{"status":"pending"}`))
				return
			}
			w.Write([]byte(`{"status":"approved","instance_id":"inst-9"}`))
		}
	}))
	defer srv.Close()
	pub, _, _ := ed25519.GenerateKey(nil)
	c := &Client{Base: srv.URL}
	e, err := c.Enroll(context.Background(), "home", pub)
	if err != nil || e.UserCode != "ABCD-EFGH" || e.VerificationURLComplete != "https://patch.example/activate#code=ABCD-EFGH" {
		t.Fatalf("enroll = %+v, %v", e, err)
	}
	if id, err := c.Poll(context.Background(), e.DeviceCode); id != "" || err != nil {
		t.Fatalf("pending poll = %q, %v", id, err)
	}
	approved = true
	if id, _ := c.Poll(context.Background(), e.DeviceCode); id != "inst-9" {
		t.Fatalf("approved poll = %q", id)
	}
}

func TestADeniedOrExpiredEnrollmentIsOver(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusGone} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			w.Write([]byte(`{"errors":["over"]}`))
		}))
		_, err := (&Client{Base: srv.URL}).Poll(context.Background(), "dev")
		srv.Close()
		if !EnrollmentOver(err) {
			t.Fatalf("%d: EnrollmentOver(%v) = false", status, err)
		}
	}
	if EnrollmentOver(&Error{Status: http.StatusBadGateway}) || EnrollmentOver(errors.New("reaching Patch")) {
		t.Fatal("a passing failure ended the enrollment")
	}
}

// signEnvelope makes a DSSE envelope as Patch's Attestations.envelope does.
func signEnvelope(key ed25519.PrivateKey, payloadType string, payload []byte) Envelope {
	var e Envelope
	e.PayloadType, e.Payload = payloadType, base64.StdEncoding.EncodeToString(payload)
	e.Signatures = append(e.Signatures, struct {
		KeyID string `json:"keyid"`
		Sig   string `json:"sig"`
	}{KeyID: "k", Sig: base64.StdEncoding.EncodeToString(ed25519.Sign(key, pae(payloadType, payload)))})
	return e
}

func TestTheRevocationFeedMustBeSignedByThePinnedKey(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	other, _, _ := ed25519.GenerateKey(nil)
	var since string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		since = r.URL.Query().Get("since")
		json.NewEncoder(w).Encode(signEnvelope(key, RevocationsType, []byte(`{"issued_at":"x","revocations":[{"id":"P1","app":"fin","reason":"malware","revoked_at":"2026-12-01T00:00:00Z"}]}`)))
	}))
	defer srv.Close()
	c := &Client{Base: srv.URL}
	got, err := c.Revocations(context.Background(), "2026-11-30T00:00:00Z", base64.StdEncoding.EncodeToString(pub))
	if err != nil || len(got) != 1 || got[0].ID != "P1" || since != "2026-11-30T00:00:00Z" {
		t.Fatalf("revocations = %+v, %v (since %q)", got, err, since)
	}
	if _, err := c.Revocations(context.Background(), "", base64.StdEncoding.EncodeToString(other)); err == nil {
		t.Fatal("a feed signed by another key was taken")
	}
}

func TestAVariantWhoseDiffDoesntMatchItsDigestIsRefused(t *testing.T) {
	diff := "--- a/x\n+++ b/x\n"
	sum := sha256.Sum256([]byte(diff))
	digest := hex.EncodeToString(sum[:])
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent := diff
		if strings.Contains(r.URL.Path, "bad") {
			sent += "tampered"
		}
		json.NewEncoder(w).Encode(map[string]any{"id": "P1", "revision": 1, "diff": sent, "diff_sha256": digest, "recipe": map[string]any{"title": "T"}})
	}))
	defer srv.Close()
	c := &Client{Base: srv.URL, Now: time.Now}
	if v, err := c.Variant(context.Background(), "good"); err != nil || v.Title() != "T" {
		t.Fatalf("variant = %+v, %v", v, err)
	}
	if _, err := c.Variant(context.Background(), "bad"); err == nil {
		t.Fatal("a tampered diff was taken")
	}
}

func TestPatchsRefusalsReachThePerson(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		w.Write([]byte(`{"errors":["intent must be at least 40 characters"]}`))
	}))
	defer srv.Close()
	_, key, _ := ed25519.GenerateKey(nil)
	_, err := (&Client{Base: srv.URL, Instance: "i", Key: key}).Publish(context.Background(), "fin", "r", "d", "")
	var pe *Error
	if !errors.As(err, &pe) || pe.Status != 422 || err.Error() != "Patch: intent must be at least 40 characters" {
		t.Fatalf("err = %v", err)
	}
}
