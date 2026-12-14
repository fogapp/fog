// Package patchreg is fog's client for Patch, the public registry of
// recipes — fixes and features for the apps fog builds from source — that
// a fog's mechanic fits to whatever version an app runs. It speaks
// patch-registry/1: reads of public listings unsigned, everything a fog
// says signed with its instance key (Ed25519) after a device-flow
// enrollment the operator approves on Patch.
package patchreg

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// DefaultURL is the public Patch.
const DefaultURL = "https://patch.fog.app"

// Client talks to one Patch. Instance and Key are empty until the fog is
// enrolled; unsigned calls work without them.
type Client struct {
	Base     string
	Instance string
	Key      ed25519.PrivateKey
	HTTP     *http.Client
	// Now stands in for the clock in tests.
	Now func() time.Time
}

// Error is Patch's answer to a call it refused: the status and the
// messages it gave, which are meant for a person.
type Error struct {
	Status   int
	Messages []string
}

func (e *Error) Error() string {
	if len(e.Messages) == 0 {
		return fmt.Sprintf("Patch answered %d", e.Status)
	}
	return "Patch: " + strings.Join(e.Messages, "; ")
}

// ErrNotEnrolled is a signed call from a fog that isn't enrolled yet.
var ErrNotEnrolled = errors.New("this fog isn't connected to Patch yet: connect it in Maintenance settings")

// Message is what a signed request's signature covers.
func Message(method, path string, ts int64, nonce string, body []byte) string {
	sum := sha256.Sum256(body)
	return strings.ToUpper(method) + "\n" + path + "\n" + strconv.FormatInt(ts, 10) + "\n" + nonce + "\n" + hex.EncodeToString(sum[:])
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func newNonce() string {
	b := make([]byte, 24)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// do sends one call; out receives the JSON answer (a 202, "not yet", has
// none).
func (c *Client) do(ctx context.Context, method, path string, payload any, signed bool, out any) (int, error) {
	var body []byte
	if payload != nil {
		body, _ = json.Marshal(payload)
	}
	base := strings.TrimRight(c.Base, "/")
	if base == "" {
		base = DefaultURL
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if signed {
		if c.Instance == "" || len(c.Key) != ed25519.PrivateKeySize {
			return 0, ErrNotEnrolled
		}
		ts, nonce := c.now().Unix(), newNonce()
		// The path signed is the one Patch sees: base's own path prefix included.
		full := req.URL.RequestURI()
		sig := ed25519.Sign(c.Key, []byte(Message(method, full, ts, nonce, body)))
		req.Header.Set("Patch-Instance", c.Instance)
		req.Header.Set("Patch-Timestamp", strconv.FormatInt(ts, 10))
		req.Header.Set("Patch-Nonce", nonce)
		req.Header.Set("Patch-Signature", base64.StdEncoding.EncodeToString(sig))
	}
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("reaching Patch: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode/100 != 2 {
		e := &Error{Status: resp.StatusCode}
		var env struct {
			Errors []string `json:"errors"`
		}
		if json.Unmarshal(raw, &env) == nil {
			e.Messages = env.Errors
		}
		return resp.StatusCode, e
	}
	if out != nil && resp.StatusCode != http.StatusAccepted && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return resp.StatusCode, fmt.Errorf("Patch's answer can't be read: %w", err)
		}
	}
	return resp.StatusCode, nil
}

// Enrollment is the start of the device flow: the operator opens
// VerificationURLComplete — VerificationURL with UserCode already in it —
// signed in to Patch, and authorizes this fog there; fog polls with
// DeviceCode. A Patch that predates the link leaves it empty, and the
// operator types UserCode at VerificationURL.
type Enrollment struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURL         string `json:"verification_url"`
	VerificationURLComplete string `json:"verification_url_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

// Enroll asks Patch to enroll a fog with this public key.
func (c *Client) Enroll(ctx context.Context, name string, pub ed25519.PublicKey) (*Enrollment, error) {
	var out Enrollment
	_, err := c.do(ctx, http.MethodPost, "/v1/instances/enroll",
		map[string]string{"name": name, "public_key": base64.StdEncoding.EncodeToString(pub)}, false, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// Poll answers the instance id once the operator approved, "" while the
// approval is pending. An enrollment that's over without one — the operator
// denied it, or its code expired — is an *Error that EnrollmentOver reports.
func (c *Client) Poll(ctx context.Context, deviceCode string) (string, error) {
	var out struct {
		InstanceID string `json:"instance_id"`
	}
	if _, err := c.do(ctx, http.MethodPost, "/v1/instances/enroll/poll", map[string]string{"device_code": deviceCode}, false, &out); err != nil {
		return "", err
	}
	return out.InstanceID, nil
}

// EnrollmentOver reports a poll Patch answered with "no, and asking again
// won't change that": the operator denied this fog (403) or the code
// expired (410). Fog starts over from Enroll.
func EnrollmentOver(err error) bool {
	var e *Error
	return errors.As(err, &e) && (e.Status == http.StatusForbidden || e.Status == http.StatusGone)
}

// Author is who made a patch.
type Author struct {
	Handle string `json:"handle"`
	Name   string `json:"name"`
}

// Card is a listed patch as Patch shows it in a list.
type Card struct {
	ID        string  `json:"id"`
	Title     string  `json:"title"`
	Kind      string  `json:"kind"`
	State     string  `json:"state"`
	Summary   string  `json:"summary"`
	Author    *Author `json:"author"`
	Installs  int     `json:"installs"`
	Revisions int     `json:"revisions"`
	Status    string  `json:"status"`
	Additions int     `json:"additions"`
	Deletions int     `json:"deletions"`
	UpdatedAt string  `json:"updated_at"`
	// FixRate is how often the fix held where it was installed (fixes lookup only).
	FixRate      *float64 `json:"fix_rate,omitempty"`
	Fingerprints []string `json:"fingerprints,omitempty"`
}

// Listings are an app's listed patches, searched by q.
func (c *Client) Listings(ctx context.Context, app, q string) ([]Card, error) {
	out := []Card{}
	path := "/v1/apps/" + url.PathEscape(app) + "/listings"
	if q != "" {
		path += "?q=" + url.QueryEscape(q)
	}
	_, err := c.do(ctx, http.MethodGet, path, nil, false, &out)
	return out, err
}

// Variant is a patch as a fog installs it.
type Variant struct {
	ID          string          `json:"id"`
	Revision    int             `json:"revision"`
	State       string          `json:"state"`
	Recipe      map[string]any  `json:"recipe"`
	BaseSHA     string          `json:"base_sha"`
	CommitSHA   string          `json:"commit_sha"`
	Diff        string          `json:"diff"`
	DiffSHA256  string          `json:"diff_sha256"`
	Attestation json.RawMessage `json:"attestation"`
	Status      string          `json:"status"`
}

// Title is the recipe's title.
func (v *Variant) Title() string { s, _ := v.Recipe["title"].(string); return s }

// Intent is the recipe's intent.
func (v *Variant) Intent() string { s, _ := v.Recipe["intent"].(string); return s }

// Variant fetches a patch's recipe and reference diff, and checks the diff
// is the one Patch's index says it is.
func (c *Client) Variant(ctx context.Context, id string) (*Variant, error) {
	var v Variant
	if _, err := c.do(ctx, http.MethodGet, "/v1/variants/"+url.PathEscape(id)+"/recipe", nil, false, &v); err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(v.Diff))
	if v.DiffSHA256 != "" && hex.EncodeToString(sum[:]) != v.DiffSHA256 {
		return nil, errors.New("the reference diff Patch sent doesn't match its own digest")
	}
	return &v, nil
}

// Published is a recipe Patch took.
type Published struct {
	ID       string    `json:"id"`
	Revision int       `json:"revision"`
	URL      string    `json:"url"`
	Findings []Finding `json:"findings"`
}

// Finding is something Patch's scan or the envelope check noticed.
type Finding struct {
	Source   string `json:"source"`
	Severity string `json:"severity"`
	Code     string `json:"code"`
	Message  string `json:"message"`
	Path     string `json:"path,omitempty"`
	Line     int    `json:"line,omitempty"`
}

// Publish sends a recipe and its reference diff as a new patch.
func (c *Client) Publish(ctx context.Context, app, recipe, diff, fogCase string) (*Published, error) {
	var out Published
	payload := map[string]string{"recipe": recipe, "diff": diff}
	if fogCase != "" {
		payload["fog_case"] = fogCase
	}
	if _, err := c.do(ctx, http.MethodPost, "/v1/apps/"+url.PathEscape(app)+"/recipes", payload, true, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Scan is whether a local fit stays inside its recipe's envelope.
type Scan struct {
	InsideEnvelope bool      `json:"inside_envelope"`
	Clean          bool      `json:"clean"`
	Findings       []Finding `json:"findings"`
	Revoked        bool      `json:"revoked"`
	Revision       int       `json:"revision"`
}

// Scan checks a diff the mechanic wrote against a variant's envelope.
func (c *Client) Scan(ctx context.Context, variant, diff string) (*Scan, error) {
	var out Scan
	if _, err := c.do(ctx, http.MethodPost, "/v1/scan", map[string]string{"variant": variant, "diff": diff}, true, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Fixes are listed patches that fix any of these flare fingerprints.
func (c *Client) Fixes(ctx context.Context, fingerprints []string) ([]Card, error) {
	var out struct {
		Fixes []Card `json:"fixes"`
	}
	if _, err := c.do(ctx, http.MethodPost, "/v1/fixes/lookup", map[string]any{"fingerprints": fingerprints}, false, &out); err != nil {
		return nil, err
	}
	return out.Fixes, nil
}

// Fit says how a variant came to run here.
type Fit struct {
	Method   string `json:"method"` // clean | three_way | ai
	Attempts int    `json:"attempts"`
	Passed   bool   `json:"passed"`
}

// Beacon is one thing that happened to a patch this fog runs. It carries
// nothing about the app's data.
type Beacon struct {
	Variant     string `json:"variant"`
	Event       string `json:"event"` // installed | fitted | removed | rolled_back | error_seen | error_cleared
	Revision    int    `json:"revision,omitempty"`
	Fit         *Fit   `json:"fit,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	At          string `json:"at,omitempty"`
}

// Beacons reports what happened; Patch counts installs only from these.
func (c *Client) Beacons(ctx context.Context, events []Beacon) error {
	if len(events) == 0 {
		return nil
	}
	if len(events) > 100 {
		events = events[:100]
	}
	_, err := c.do(ctx, http.MethodPost, "/v1/beacons", map[string]any{"events": events}, true, nil)
	return err
}

// Key is one of Patch's attestation keys.
type Key struct {
	KeyID     string `json:"keyid"`
	Algorithm string `json:"algorithm"`
	PublicKey string `json:"public_key"`
}

// Keys are Patch's attestation keys.
func (c *Client) Keys(ctx context.Context) ([]Key, error) {
	var out struct {
		Keys []Key `json:"keys"`
	}
	_, err := c.do(ctx, http.MethodGet, "/v1/keys", nil, false, &out)
	return out.Keys, err
}

// Envelope is a DSSE envelope Patch signed.
type Envelope struct {
	PayloadType string `json:"payloadType"`
	Payload     string `json:"payload"`
	Signatures  []struct {
		KeyID string `json:"keyid"`
		Sig   string `json:"sig"`
	} `json:"signatures"`
}

// pae is DSSE's pre-authentication encoding: what the signature covers.
func pae(payloadType string, payload []byte) []byte {
	return []byte(fmt.Sprintf("DSSEv1 %d %s %d %s", len(payloadType), payloadType, len(payload), payload))
}

// Open checks the envelope is signed by key (base64 Ed25519) and has the
// expected payload type, and answers its payload.
func (e *Envelope) Open(key, payloadType string) ([]byte, error) {
	if e.PayloadType != payloadType {
		return nil, fmt.Errorf("expected a %s envelope, got %q", payloadType, e.PayloadType)
	}
	pub, err := base64.StdEncoding.DecodeString(key)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return nil, errors.New("Patch's key isn't an Ed25519 public key")
	}
	payload, err := base64.StdEncoding.DecodeString(e.Payload)
	if err != nil {
		return nil, errors.New("the envelope's payload isn't base64")
	}
	for _, s := range e.Signatures {
		sig, err := base64.StdEncoding.DecodeString(s.Sig)
		if err == nil && ed25519.Verify(pub, pae(e.PayloadType, payload), sig) {
			return payload, nil
		}
	}
	return nil, errors.New("the envelope isn't signed by Patch's key")
}

// Revocation is a patch Patch withdrew.
type Revocation struct {
	ID        string `json:"id"`
	App       string `json:"app"`
	Reason    string `json:"reason"`
	RevokedAt string `json:"revoked_at"`
}

// RevocationsType is the revocation feed's payload type.
const RevocationsType = "application/vnd.patch.revocations+json"

// Revocations fetches the revocation feed since a time ("" for all of it)
// and checks it is signed by key, the Patch key fog pinned at enrollment.
func (c *Client) Revocations(ctx context.Context, since, key string) ([]Revocation, error) {
	path := "/v1/revocations"
	if since != "" {
		path += "?since=" + url.QueryEscape(since)
	}
	var env Envelope
	if _, err := c.do(ctx, http.MethodGet, path, nil, false, &env); err != nil {
		return nil, err
	}
	payload, err := env.Open(key, RevocationsType)
	if err != nil {
		return nil, err
	}
	var feed struct {
		Revocations []Revocation `json:"revocations"`
	}
	if err := json.Unmarshal(payload, &feed); err != nil {
		return nil, err
	}
	return feed.Revocations, nil
}

// ShareFit offers a local fit that passed its acceptance tests to the
// patch's author, as a proposal they decide on.
func (c *Client) ShareFit(ctx context.Context, variant, diff, base, notes string) (int, error) {
	var out struct {
		Revision int `json:"revision"`
	}
	payload := map[string]any{"diff": diff, "base_sha": base, "passed": true, "notes": notes}
	if _, err := c.do(ctx, http.MethodPost, "/v1/variants/"+url.PathEscape(variant)+"/fits", payload, true, &out); err != nil {
		return 0, err
	}
	return out.Revision, nil
}
