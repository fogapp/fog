// Package maintenance is fog's Maintenance surface: the mechanic (an AI
// agent that investigates what the Inbox raises and proposes changes), the
// cases it works in, and the plans an operator approves before anything it
// wrote reaches a running app. See docs/maintenance.md.
//
// This file is the mechanic's provider: which model it runs on, the ways it
// has to that model, and where it reads Glass. There are two ways. Through
// think, the household's own app, with a key think minted for fog: think
// holds the provider keys and keeps the account of what was asked. And
// with a key of fog's own, for Anthropic or OpenRouter, which is what the
// mechanic falls back on when think is the thing that's broken. The keys
// rest in the vault as system secrets and are never handed back to the UI —
// the UI learns only whether one is set.
package maintenance

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"gitea.lan/matthew/fog/internal/store"
	"gitea.lan/matthew/fog/internal/vault"
)

// Setting and secret keys. The model and Glass's address are plain
// settings; the two credentials are vault secrets under app id 0.
const (
	SettingModel    = "maintenance_model"
	SettingGlassURL = "maintenance_glass_mcp_url"
	SecretAPIKey    = "maintenance_anthropic_key"
	SecretGlassKey  = "maintenance_glass_mcp_token"
	// SettingKeyProvider says whose key SecretAPIKey is. The secret keeps
	// the name it had when it could only be Anthropic's.
	SettingKeyProvider = "maintenance_key_provider"
	// SecretThinkKey is the key think minted for fog, and SettingThinkID
	// think's name for it, which is what revokes it.
	SecretThinkKey = "maintenance_think_key"
	SettingThinkID = "maintenance_think_id"
)

// Whose key the mechanic's own key is.
const (
	KeyAnthropic  = "anthropic"
	KeyOpenRouter = "openrouter"
)

// How the mechanic stands with think.
const (
	ThinkAbsent    = ""          // no think app is installed
	ThinkAvailable = "available" // installed, and the mechanic has no key for it
	ThinkConnected = "connected" // think minted the mechanic a key
)

// ThinkLink is fog's own line to the think app, for the mechanic: fog
// isn't an app, so nothing connects it on an Integrations tab. The server
// makes the calls as it does for an app (fog-integration/1).
type ThinkLink interface {
	// Installed reports whether there is a think app at all.
	Installed() bool
	// Base is where think's API answers fogd right now. A container's
	// address changes with every deploy, so it's asked for each call.
	Base(ctx context.Context) (string, error)
	// Mint has think make a key for fog, and Revoke has it take one back,
	// by the id Mint answered.
	Mint(ctx context.Context) (id, key string, err error)
	Revoke(ctx context.Context, id string) error
}

// DefaultModel is the model the mechanic runs on until the operator picks
// another.
const DefaultModel = "claude-opus-5-5"

// Provider is the mechanic's provider as the UI sees it: never a secret,
// only whether each one is set.
type Provider struct {
	Model string `json:"model"`
	// Think is how the mechanic stands with the think app: connected, it
	// asks think first.
	Think string `json:"think" ts:"\"\" | \"available\" | \"connected\""`
	// KeySet says the mechanic has a key of its own, and KeyProvider whose
	// it is. With think connected it is only the fallback.
	KeySet      bool   `json:"keySet"`
	KeyProvider string `json:"keyProvider" ts:"\"anthropic\" | \"openrouter\""`
	// Ready says the mechanic can run at all: it has one way to a model.
	// Glass is optional — without it the mechanic reads fog alone.
	Ready    bool   `json:"ready"`
	GlassURL string `json:"glassUrl,omitempty"`
	// GlassTokenSet says a bearer token for Glass's MCP server is stored.
	GlassTokenSet bool `json:"glassTokenSet"`
}

// ProviderUpdate is a change to the provider. A nil field is left as it is;
// an empty string clears it (for a secret, deletes it).
type ProviderUpdate struct {
	Model       *string `json:"model,omitempty"`
	APIKey      *string `json:"apiKey,omitempty"`
	KeyProvider *string `json:"keyProvider,omitempty"`
	GlassURL    *string `json:"glassUrl,omitempty"`
	GlassToken  *string `json:"glassToken,omitempty"`
}

// Config holds what the provider is read from.
type Config struct {
	Store *store.Store
	Vault vault.Cipher
	// Think is nil where fog can't reach its apps (tests, no engine).
	Think ThinkLink
	// PatchHTTP stands in for the client fog reaches Patch with, in tests.
	PatchHTTP *http.Client
}

func (c Config) secrets() vault.Secrets { return vault.Secrets{Store: c.Store, Vault: c.Vault} }

// LoadProvider reads the provider's public view.
func (c Config) LoadProvider() (Provider, error) {
	p := Provider{Model: DefaultModel, KeyProvider: KeyAnthropic}
	if m, err := c.Store.GetSetting(SettingModel); err != nil {
		return p, err
	} else if m != "" {
		p.Model = m
	}
	if k, err := c.Store.GetSetting(SettingKeyProvider); err != nil {
		return p, err
	} else if k == KeyOpenRouter {
		p.KeyProvider = k
	}
	if connected, err := c.hasSecret(SecretThinkKey); err != nil {
		return p, err
	} else if connected {
		p.Think = ThinkConnected
	} else if c.Think != nil && c.Think.Installed() {
		p.Think = ThinkAvailable
	}
	u, err := c.Store.GetSetting(SettingGlassURL)
	if err != nil {
		return p, err
	}
	p.GlassURL = u
	if p.KeySet, err = c.hasSecret(SecretAPIKey); err != nil {
		return p, err
	}
	if p.GlassTokenSet, err = c.hasSecret(SecretGlassKey); err != nil {
		return p, err
	}
	p.Ready = p.KeySet || p.Think == ThinkConnected
	return p, nil
}

func (c Config) hasSecret(key string) (bool, error) {
	_, err := c.Store.GetSecret(0, key)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// SaveProvider applies an update, checking every field before writing any.
func (c Config) SaveProvider(u ProviderUpdate) error {
	if u.Model != nil {
		if err := validModel(*u.Model); err != nil {
			return err
		}
	}
	if u.GlassURL != nil {
		if err := validGlassURL(*u.GlassURL); err != nil {
			return err
		}
	}
	if u.APIKey != nil && strings.ContainsAny(strings.TrimSpace(*u.APIKey), " \t\r\n") {
		return fmt.Errorf("an API key has no spaces in it")
	}
	if u.KeyProvider != nil && *u.KeyProvider != KeyAnthropic && *u.KeyProvider != KeyOpenRouter {
		return fmt.Errorf("the mechanic's own key is Anthropic's or OpenRouter's, not %q", *u.KeyProvider)
	}
	if u.KeyProvider != nil {
		if err := c.Store.SetSetting(SettingKeyProvider, *u.KeyProvider); err != nil {
			return err
		}
	}
	if u.Model != nil {
		if err := c.Store.SetSetting(SettingModel, strings.TrimSpace(*u.Model)); err != nil {
			return err
		}
	}
	if u.GlassURL != nil {
		if err := c.Store.SetSetting(SettingGlassURL, strings.TrimSpace(*u.GlassURL)); err != nil {
			return err
		}
	}
	if err := c.putSecret(SecretAPIKey, u.APIKey); err != nil {
		return err
	}
	return c.putSecret(SecretGlassKey, u.GlassToken)
}

func (c Config) putSecret(key string, v *string) error {
	if v == nil {
		return nil
	}
	val := strings.TrimSpace(*v)
	if val == "" {
		return c.Store.DeleteSecret(0, key)
	}
	return c.secrets().Put(0, key, val)
}

// secret is a system secret in plaintext, or "" when none is stored.
func (c Config) secret(key string) (string, error) {
	v, err := c.secrets().Get(0, key)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	return v, err
}

// ConnectThink has think mint the mechanic a key, and keeps it. A key it
// already had is revoked once the new one is safe.
func (c Config) ConnectThink(ctx context.Context) error {
	if c.Think == nil || !c.Think.Installed() {
		return errors.New("think isn't installed; install it from the app store first")
	}
	old, err := c.Store.GetSetting(SettingThinkID)
	if err != nil {
		return err
	}
	id, key, err := c.Think.Mint(ctx)
	if err != nil {
		return err
	}
	if err := c.secrets().Put(0, SecretThinkKey, key); err != nil {
		c.Think.Revoke(ctx, id)
		return err
	}
	if err := c.Store.SetSetting(SettingThinkID, id); err != nil {
		return err
	}
	if old != "" && old != id {
		c.Think.Revoke(ctx, old)
	}
	return nil
}

// DisconnectThink has think revoke the mechanic's key, and forgets it. A
// think that is installed and can't be told keeps the key here, so the
// operator can try again and nothing is left working that looks removed; a
// think that is gone has nothing to tell.
func (c Config) DisconnectThink(ctx context.Context) error {
	id, err := c.Store.GetSetting(SettingThinkID)
	if err != nil {
		return err
	}
	if id != "" && c.Think != nil && c.Think.Installed() {
		if err := c.Think.Revoke(ctx, id); err != nil {
			return fmt.Errorf("think didn't take its key back, so the mechanic still has it: %w", err)
		}
	}
	if err := c.Store.DeleteSecret(0, SecretThinkKey); err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	return c.Store.SetSetting(SettingThinkID, "")
}

// messenger is the mechanic's line to its model as the provider stands now:
// think first when it's connected, then the mechanic's own key.
func (c Config) messenger(log *slog.Logger) (messenger, error) {
	r := &routes{log: log}
	if c.Think != nil {
		key, err := c.secret(SecretThinkKey)
		if err != nil {
			return nil, err
		}
		if key != "" {
			r.think = newThink(key, c.Think.Base)
		}
	}
	key, err := c.secret(SecretAPIKey)
	if err != nil {
		return nil, err
	}
	if key != "" {
		kind, err := c.Store.GetSetting(SettingKeyProvider)
		if err != nil {
			return nil, err
		}
		if kind == KeyOpenRouter {
			r.direct = newOpenRouter(key)
		} else {
			r.direct = newClaude(key)
		}
	}
	// A nil *claude in the interface would not be nil.
	if r.think == nil && r.direct == nil {
		return nil, ErrNotReady
	}
	return r, nil
}

// validModel accepts a model id as the providers name them: lowercase
// letters, digits, dots and dashes, and OpenRouter's maker/model:variant.
// Empty puts the default back.
func validModel(m string) error {
	m = strings.TrimSpace(m)
	for _, r := range m {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '.' || r == '/' || r == ':') {
			return fmt.Errorf("%q is not a model id", m)
		}
	}
	if len(m) > 64 {
		return fmt.Errorf("a model id is shorter than that")
	}
	return nil
}

func validGlassURL(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("Glass's MCP address is an http:// or https:// URL")
	}
	if u.User != nil {
		return fmt.Errorf("put Glass's token in its own field, not in the URL")
	}
	return nil
}

// GlassToken is Glass's MCP bearer token, or "" when none is stored.
func (c Config) GlassToken() (string, error) {
	v, err := c.secrets().Get(0, SecretGlassKey)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	return v, err
}
