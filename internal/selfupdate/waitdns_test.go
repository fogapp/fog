package selfupdate

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"gitea.lan/matthew/fog/internal/store/storetest"
)

// noDNS fails every request with the lookup error a resolver that isn't
// answering yet gives, until up is set.
type noDNS struct {
	up   atomic.Bool
	next http.RoundTripper
}

func (n *noDNS) RoundTrip(req *http.Request) (*http.Response, error) {
	if !n.up.Load() {
		return nil, &net.DNSError{Err: "server misbehaving", Name: req.URL.Hostname(), Server: "127.0.0.53:53"}
	}
	return n.next.RoundTrip(req)
}

func dnsUpdater(t *testing.T) (*Updater, *noDNS) {
	t.Helper()
	s := newSigner(t)
	mux := http.NewServeMux()
	s.serve(mux, "/latest.json", manifestJSON("v9.9.9"))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	st, err := storetest.Open(filepath.Join(t.TempDir(), "fog.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.SetSetting(SettingUpdateBaseURL, srv.URL+"/latest.json"); err != nil {
		t.Fatal(err)
	}
	tr := &noDNS{next: http.DefaultTransport}
	u := s.updater()
	u.Store, u.transport = st, tr
	return u, tr
}

// Just after fogd restarts, its own DNS isn't answering yet: the check
// waits for it and asks again, instead of showing a lookup error.
func TestCheckWaitsForTheHouseDNS(t *testing.T) {
	u, tr := dnsUpdater(t)
	waited := 0
	u.WaitDNS = func(context.Context) bool {
		waited++
		tr.up.Store(true)
		return true
	}
	res := u.Check(context.Background())
	if res.Error != "" || res.LatestVersion != "v9.9.9" {
		t.Fatalf("check = %+v, want v9.9.9 and no error", res)
	}
	if waited != 1 {
		t.Errorf("waited %d times, want 1", waited)
	}
}

// A DNS server that never comes up leaves the lookup error to be said.
func TestCheckSaysTheLookupErrorWhenDNSStaysDown(t *testing.T) {
	u, _ := dnsUpdater(t)
	u.WaitDNS = func(context.Context) bool { return false }
	res := u.Check(context.Background())
	if !strings.Contains(res.Error, "server misbehaving") {
		t.Fatalf("error = %q, want the lookup error", res.Error)
	}
}

// Any other failure is not a reason to wait.
func TestCheckDoesNotWaitOnOtherErrors(t *testing.T) {
	u, tr := dnsUpdater(t)
	tr.up.Store(true)
	st := u.Store
	if err := st.SetSetting(SettingUpdateBaseURL, "http://127.0.0.1:1/latest.json"); err != nil {
		t.Fatal(err)
	}
	u.WaitDNS = func(context.Context) bool {
		t.Error("waited for DNS on a refused connection")
		return true
	}
	if res := u.Check(context.Background()); res.Error == "" {
		t.Fatal("check against a closed port succeeded")
	}
}
