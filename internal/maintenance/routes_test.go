package maintenance

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

// fakeThink is fog's line to a think that mints and revokes, and answers
// at base.
type fakeThink struct {
	gone    bool
	base    string
	baseErr error
	minted  int
	revoked []string
	deaf    bool
}

func (f *fakeThink) Installed() bool { return !f.gone }
func (f *fakeThink) Base(context.Context) (string, error) {
	return f.base, f.baseErr
}
func (f *fakeThink) Mint(context.Context) (string, string, error) {
	f.minted++
	return "id" + string(rune('0'+f.minted)), "tfk_minted" + string(rune('0'+f.minted)), nil
}
func (f *fakeThink) Revoke(_ context.Context, id string) error {
	if f.deaf {
		return errors.New("can't reach think")
	}
	f.revoked = append(f.revoked, id)
	return nil
}

func TestTheMechanicConnectsItselfToThink(t *testing.T) {
	c := testConfig(t)
	if p, _ := c.LoadProvider(); p.Think != ThinkAbsent || p.Ready {
		t.Fatalf("with no think installed: %+v", p)
	}
	if err := c.ConnectThink(context.Background()); err == nil {
		t.Fatal("there is no think to connect to")
	}
	think := &fakeThink{}
	c.Think = think
	if p, _ := c.LoadProvider(); p.Think != ThinkAvailable || p.Ready {
		t.Fatalf("installed and not connected: %+v", p)
	}
	if err := c.ConnectThink(context.Background()); err != nil {
		t.Fatal(err)
	}
	p, _ := c.LoadProvider()
	if p.Think != ThinkConnected || !p.Ready || p.KeySet {
		t.Fatalf("think alone is a way to a model: %+v", p)
	}
	if key, _ := c.secret(SecretThinkKey); key != "tfk_minted1" {
		t.Fatalf("the key think minted is kept: %q", key)
	}

	// Connecting again takes a new key and hands the old one back.
	if err := c.ConnectThink(context.Background()); err != nil {
		t.Fatal(err)
	}
	if key, _ := c.secret(SecretThinkKey); key != "tfk_minted2" || len(think.revoked) != 1 || think.revoked[0] != "id1" {
		t.Fatalf("key %q, revoked %v", key, think.revoked)
	}

	// A think that can't be told keeps its key here; one that's gone has
	// nothing to tell.
	think.deaf = true
	if err := c.DisconnectThink(context.Background()); err == nil {
		t.Fatal("the key is still good at think, so it isn't forgotten here")
	}
	if p, _ := c.LoadProvider(); p.Think != ThinkConnected {
		t.Fatalf("%+v", p)
	}
	think.gone = true
	if err := c.DisconnectThink(context.Background()); err != nil {
		t.Fatal(err)
	}
	if p, _ := c.LoadProvider(); p.Think != ThinkAbsent || p.Ready {
		t.Fatalf("%+v", p)
	}
}

func TestTheKeyOfItsOwnIsAnthropicsOrOpenRouters(t *testing.T) {
	c := testConfig(t)
	if err := c.SaveProvider(ProviderUpdate{KeyProvider: ptr("openai")}); err == nil {
		t.Fatal("only the two it can call")
	}
	if p, _ := c.LoadProvider(); p.KeyProvider != KeyAnthropic {
		t.Fatalf("a key is Anthropic's until it's said otherwise: %+v", p)
	}
	if err := c.SaveProvider(ProviderUpdate{APIKey: ptr("sk-or-test"), KeyProvider: ptr(KeyOpenRouter), Model: ptr("openai/gpt-5")}); err != nil {
		t.Fatal(err)
	}
	if p, _ := c.LoadProvider(); p.KeyProvider != KeyOpenRouter || !p.Ready || p.Model != "openai/gpt-5" {
		t.Fatalf("%+v", p)
	}
	m, err := c.messenger(nil)
	if err != nil {
		t.Fatal(err)
	}
	if r := m.(*routes); r.think != nil || r.direct.(*claude).via != viaOpenRouter {
		t.Fatalf("%+v", r)
	}
	c.SaveProvider(ProviderUpdate{APIKey: ptr("")})
	if _, err := c.messenger(nil); !errors.Is(err, ErrNotReady) {
		t.Fatalf("with no way to a model: %v", err)
	}
}

func TestOpenRouterIsAskedInItsOwnWords(t *testing.T) {
	api := &fakeAPI{replies: []func(http.ResponseWriter){answer(200, apiReply)}}
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	c := newOpenRouter("sk-or-test")
	if c.baseURL != "https://openrouter.ai/api" {
		t.Fatalf("OpenRouter answers the Messages API under /api: %s", c.baseURL)
	}
	c.baseURL = srv.URL
	req := sampleRequest(t)
	resp, err := c.New(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	body, h := api.bodies[0], api.headers[0]
	if !strings.Contains(body, `"model":"anthropic/claude-opus-5.5"`) || strings.Contains(body, "fallbacks") {
		t.Errorf("the model by OpenRouter's name, and no fallback field: %s", body)
	}
	if h.Get("Authorization") != "Bearer sk-or-test" || h.Get("Anthropic-Beta") != "" || h.Get("Anthropic-Version") != "" {
		t.Errorf("%+v", h)
	}
	if req.Model != "claude-opus-5-5" || req.Fallbacks != "default" {
		t.Error("the caller's request is left as it was, for the next route")
	}
	if resp.via != viaOpenRouter {
		t.Errorf("via %q", resp.via)
	}
	for id, want := range map[string]string{
		"claude-opus-5-5": "anthropic/claude-opus-5.5", "claude-opus-5": "anthropic/claude-opus-5",
		"claude-haiku-4-5-20251001": "anthropic/claude-haiku-4.5", "openai/gpt-5": "openai/gpt-5",
	} {
		if got := openRouterModel(id); got != want {
			t.Errorf("%s is %s there, not %s", id, want, got)
		}
	}
}

// thinkSays is think refusing for itself, as its house endpoint does.
func thinkSays(status int, msg string) func(http.ResponseWriter) {
	return answer(status, `{"error":{"message":"`+msg+`","type":"think","code":`+strconv.Itoa(status)+`}}`)
}

func TestTheMechanicsOwnKeyAnswersOnlyWhenThinkCant(t *testing.T) {
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	overloaded := `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`
	for _, c := range []struct {
		name string
		// think's replies; none means it can't be found at all.
		think   []func(http.ResponseWriter)
		via     string
		failure string
	}{
		{name: "think answers", think: []func(http.ResponseWriter){answer(200, apiReply)}, via: viaThink},
		{name: "think isn't running", via: viaAnthropic},
		{name: "think doesn't know the key", think: []func(http.ResponseWriter){thinkSays(401, "that key isn't this house's")}, via: viaAnthropic},
		{name: "think keeps the mechanic local", think: []func(http.ResponseWriter){thinkSays(403, "fog may only ask the house's own models")}, via: viaAnthropic},
		{name: "think has no provider for it", think: []func(http.ResponseWriter){thinkSays(404, "no machine in the house has a model named claude-opus-5-5")}, via: viaAnthropic},
		{name: "think is in trouble", think: []func(http.ResponseWriter){thinkSays(502, "Anthropic didn't answer"), thinkSays(502, "x"), thinkSays(502, "x")}, via: viaAnthropic},
		// Not think's doing, or not the mechanic's to step around.
		{name: "the cap is reached", think: []func(http.ResponseWriter){thinkSays(402, "the house has spent its cap")}, failure: "402"},
		{name: "the provider refuses the request", think: []func(http.ResponseWriter){
			answer(400, `{"type":"error","error":{"type":"invalid_request_error","message":"bad"}}`)}, failure: "400"},
		{name: "the provider has no such model", think: []func(http.ResponseWriter){
			answer(404, `{"type":"error","error":{"type":"not_found_error","message":"model: x"}}`)}, failure: "404"},
		{name: "the provider is overloaded", think: []func(http.ResponseWriter){
			answer(529, overloaded, "x-should-retry", "false")}, failure: "529"},
	} {
		t.Run(c.name, func(t *testing.T) {
			thinkAPI := &fakeAPI{replies: c.think}
			thinkSrv := httptest.NewServer(thinkAPI)
			t.Cleanup(thinkSrv.Close)
			direct, directAPI := testClaude(t, answer(200, apiReply))
			link := &fakeThink{base: thinkSrv.URL}
			if c.think == nil {
				link.baseErr = errors.New("think has no running container fog can reach")
			}
			r := &routes{think: newThink("tfk_test", link.Base), direct: direct, log: quiet}
			resp, err := r.New(context.Background(), sampleRequest(t))
			if c.failure != "" {
				if err == nil || !strings.Contains(err.Error(), "through think") || !strings.Contains(err.Error(), c.failure) || len(directAPI.bodies) != 0 {
					t.Fatalf("the failure is think's to report, and the mechanic's own key isn't used: %v (%d direct calls)", err, len(directAPI.bodies))
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if resp.via != c.via {
				t.Fatalf("answered via %q, want %q", resp.via, c.via)
			}
			if c.via == viaThink {
				// Asked as Anthropic would be, with think's key.
				if thinkAPI.bodies[0] != sdkRequest || thinkAPI.headers[0].Get("Authorization") != "Bearer tfk_test" ||
					thinkAPI.headers[0].Get("Anthropic-Beta") == "" || len(directAPI.bodies) != 0 {
					t.Errorf("%s %+v", thinkAPI.bodies[0], thinkAPI.headers[0])
				}
			} else if directAPI.bodies[0] != sdkRequest || directAPI.headers[0].Get("Authorization") != "Bearer sk-test" {
				t.Errorf("the same request goes to the mechanic's own key: %s", directAPI.bodies[0])
			}
		})
	}

	// With no key of its own, think's failure is the turn's.
	link := &fakeThink{baseErr: errors.New("think has no running container fog can reach")}
	if _, err := (&routes{think: newThink("tfk_test", link.Base)}).New(context.Background(), sampleRequest(t)); err == nil || !strings.Contains(err.Error(), "through think") {
		t.Fatalf("%v", err)
	}
}
