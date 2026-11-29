package signin

import (
	"context"
	"net"
	"net/http"
	"strings"
	"time"
)

// lookupHost is the resolver LocalFallbackClient asks; a test swaps it.
var lookupHost = net.DefaultResolver.LookupHost

// LocalFallbackClient is the HTTP client fog reaches its own apps with: a
// logout token to an app's back channel, a SCIM push. Those addresses are
// the apps' public names, under the household's domain — names in a public
// zone, which stop resolving the moment the Internet is down. A sign-out
// that cannot be delivered leaves a session open in an app the person
// believes they have left, for as long as the outage lasts.
//
// So a name under the domain that does not resolve is dialled at this
// machine instead, where the proxy answers for every app. The request is
// otherwise unchanged: TLS still names and verifies the app's own
// hostname. A name that does resolve is dialled where it points, exactly
// as before — it may be a host the household runs somewhere else.
func LocalFallbackClient(domain func() string) *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if host, port, err := net.SplitHostPort(addr); err == nil && underDomain(host, domain()) {
			// Bounded well inside the callers' own deadlines: a resolver
			// with no upstream can take its whole timeout to say no.
			lctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			_, lerr := lookupHost(lctx, host)
			cancel()
			if lerr != nil && ctx.Err() == nil {
				addr = net.JoinHostPort("127.0.0.1", port)
			}
		}
		return dialer.DialContext(ctx, network, addr)
	}
	return &http.Client{Transport: tr, Timeout: 15 * time.Second}
}

// underDomain reports whether host is the domain or a name beneath it.
func underDomain(host, domain string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	domain = strings.ToLower(strings.TrimSuffix(domain, "."))
	if domain == "" || net.ParseIP(host) != nil {
		return false
	}
	return host == domain || strings.HasSuffix(host, "."+domain)
}
