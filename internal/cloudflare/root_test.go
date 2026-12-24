package cloudflare

import (
	"context"
	"testing"
)

func (f *fakeAPI) named(name string) []Record {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Record
	for _, r := range f.records {
		if r.Name == name {
			out = append(out, r)
		}
	}
	return out
}

// The domain's own record is kept like the wildcard: created, corrected,
// strays on the name removed — and the wildcard, and every other name,
// left as they were.
func TestEnsureRootAddressKeepsTheDomainsOwnRecord(t *testing.T) {
	f, c := newFake(t, []Record{
		{ID: "w", Type: "A", Name: "*.example.net", Content: "10.0.0.9"},
		{ID: "s", Type: "AAAA", Name: "example.net", Content: "::1"},
		{ID: "mx", Type: "MX", Name: "example.net", Content: "mail.example.org"},
	})
	action, err := c.EnsureRootAddress(context.Background(), "z1", "example.net", "192.168.1.200", TTLLAN)
	if err != nil || action != "created" {
		t.Fatalf("action = %q, %v; want created", action, err)
	}
	got := f.named("example.net")
	addr := 0
	for _, r := range got {
		if addressType(r.Type) {
			addr++
			if r.Type != "A" || r.Content != "192.168.1.200" || r.Proxied {
				t.Errorf("record: %+v", r)
			}
		}
	}
	if addr != 1 || len(got) != 2 {
		t.Fatalf("records on the domain: %+v", got)
	}
	if w := f.wildcards("example.net"); len(w) != 1 || w[0].Content != "10.0.0.9" {
		t.Fatalf("wildcard touched: %+v", w)
	}
}

// A Cloudflare Tunnel carrying the domain is its proxied CNAME, which an A
// record would replace, taking the domain out of the tunnel. It is left be.
func TestEnsureRootAddressLeavesATunnelsRecord(t *testing.T) {
	tunnel := Record{ID: "t", Type: "CNAME", Name: "example.net", Content: "0b1c2d3e.cfargotunnel.com", Proxied: true}
	f, c := newFake(t, []Record{tunnel})
	action, err := c.EnsureRootAddress(context.Background(), "z1", "example.net", "192.168.1.200", TTLLAN)
	if err != nil || action != ActionTunnel {
		t.Fatalf("action = %q, %v; want %q", action, err, ActionTunnel)
	}
	if got := f.named("example.net"); len(got) != 1 || got[0] != tunnel {
		t.Fatalf("records on the domain: %+v", got)
	}
}
