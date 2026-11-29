package signin

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

// With the Internet down the household's names stop resolving; fog still
// reaches its own apps, at this machine, and leaves every other name alone.
func TestLocalFallbackClient(t *testing.T) {
	var gotHost string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { gotHost = r.Host }))
	defer srv.Close()
	port := mustPort(t, srv.URL)

	resolves := false
	old := lookupHost
	lookupHost = func(ctx context.Context, host string) ([]string, error) {
		if resolves {
			return []string{"192.0.2.1"}, nil
		}
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	defer func() { lookupHost = old }()

	c := LocalFallbackClient(func() string { return "home.example" })
	res, err := c.Get("http://notes.home.example:" + port + "/logout")
	if err != nil {
		t.Fatalf("an app's name that does not resolve was not dialled locally: %v", err)
	}
	res.Body.Close()
	if gotHost != "notes.home.example:"+port {
		t.Errorf("the app saw Host %q, want its own name", gotHost)
	}

	for host, want := range map[string]bool{
		"home.example": true, "a.b.home.example": true, "HOME.example.": true,
		"nothome.example": false, "home.example.evil.test": false, "127.0.0.1": false, "": false,
	} {
		if got := underDomain(host, "home.example"); got != want {
			t.Errorf("underDomain(%q) = %v, want %v", host, got, want)
		}
	}
	if underDomain("anything.test", "") {
		t.Error("with no domain set, nothing is the household's")
	}

	// A name that resolves is dialled where it points: here, nowhere.
	resolves = true
	c = LocalFallbackClient(func() string { return "invalid" })
	_, err = c.Get("http://elsewhere.invalid:" + port + "/")
	var dns *net.DNSError
	if err == nil || !errors.As(err, &dns) {
		t.Errorf("a resolving name was not left to the resolver: %v", err)
	}
}

func mustPort(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u.Port()
}
