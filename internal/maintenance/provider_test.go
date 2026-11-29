package maintenance

import (
	"path/filepath"
	"testing"

	"gitea.lan/matthew/fog/internal/store/storetest"
	"gitea.lan/matthew/fog/internal/vault"
)

func testConfig(t *testing.T) Config {
	t.Helper()
	dir := t.TempDir()
	st, err := storetest.Open(filepath.Join(dir, "fog.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	v, err := vault.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return Config{Store: st, Vault: v}
}

func ptr(s string) *string { return &s }

func TestProviderKeepsSecretsOutOfItsView(t *testing.T) {
	c := testConfig(t)
	p, err := c.LoadProvider()
	if err != nil {
		t.Fatal(err)
	}
	if p.Model != DefaultModel || p.KeySet || p.Ready {
		t.Fatalf("fresh provider = %+v", p)
	}
	if err := c.SaveProvider(ProviderUpdate{APIKey: ptr("sk-ant-test"), GlassURL: ptr("https://glass.home/mcp"), GlassToken: ptr("gt")}); err != nil {
		t.Fatal(err)
	}
	p, _ = c.LoadProvider()
	if !p.KeySet || !p.GlassTokenSet || p.GlassURL != "https://glass.home/mcp" || !p.Ready {
		t.Fatalf("after save = %+v", p)
	}
	if k, _ := c.secret(SecretAPIKey); k != "sk-ant-test" {
		t.Fatalf("APIKey = %q", k)
	}
	// An empty value deletes the secret; a nil one leaves it.
	if err := c.SaveProvider(ProviderUpdate{APIKey: ptr("")}); err != nil {
		t.Fatal(err)
	}
	p, _ = c.LoadProvider()
	if p.KeySet || !p.GlassTokenSet {
		t.Fatalf("after clearing the key = %+v", p)
	}
}

func TestProviderRefusesBadValuesBeforeWritingAny(t *testing.T) {
	c := testConfig(t)
	for _, u := range []ProviderUpdate{
		{Model: ptr("Claude Opus"), APIKey: ptr("k")},
		{GlassURL: ptr("ftp://glass"), APIKey: ptr("k")},
		{GlassURL: ptr("https://user:pw@glass/mcp"), APIKey: ptr("k")},
		{APIKey: ptr("two words")},
	} {
		if err := c.SaveProvider(u); err == nil {
			t.Errorf("%+v was accepted", u)
		}
	}
	if p, _ := c.LoadProvider(); p.KeySet {
		t.Fatal("a refused update still stored its key")
	}
}
