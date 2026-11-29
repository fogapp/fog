package ipguard

import (
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"time"
)

// ErrDenied is the refusal for an address fog will not dial on someone's
// say-so.
var ErrDenied = errors.New("that address is not one fog will fetch")

// ErrResolution marks a refusal that came from looking the name up: it did
// not resolve, or resolved somewhere private. Still a refusal — but it says
// as much about the network at that moment as about the URL. With the
// Internet down a public name stops resolving, and a router or captive
// portal may answer it with a LAN address, so a caller deciding whether a
// stored URL is dead for good must not take this as proof.
var ErrResolution = errors.New("the name could not be resolved to a public address")

type resolutionError struct{ err error }

func (e resolutionError) Error() string { return e.err.Error() }
func (e resolutionError) Unwrap() error { return e.err }
func (e resolutionError) Is(target error) bool {
	return target == ErrResolution
}

// ParsePublicURL accepts an http(s) URL whose host resolves only to public
// addresses. Anything else — loopback, RFC 1918, link-local, ULA, IPv4-mapped
// tricks — is refused before a single byte is fetched, so a message cannot
// make fog probe its own network.
func ParsePublicURL(raw string, resolve func(host string) ([]string, error)) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", ErrDenied
	}
	if u.User != nil {
		return "", ErrDenied
	}
	host := u.Hostname()
	if host == "" || strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".local") || strings.HasSuffix(strings.ToLower(host), ".lan") {
		return "", ErrDenied
	}
	if ip := net.ParseIP(host); ip != nil {
		if !publicIP(ip) {
			return "", ErrDenied
		}
		return u.String(), nil
	}
	if resolve == nil {
		resolve = net.LookupHost
	}
	addrs, err := resolve(host)
	if err != nil || len(addrs) == 0 {
		return "", resolutionError{errors.New("that host does not resolve")}
	}
	for _, a := range addrs {
		ip := net.ParseIP(a)
		if ip == nil || !publicIP(ip) {
			return "", resolutionError{ErrDenied}
		}
	}
	return u.String(), nil
}

// PublicClient fetches only from public addresses, checked on the address
// actually dialed — after resolution, so DNS rebinding can't slip a private
// one past the URL check — and never through a proxy, which would dial on
// our behalf where this check can't see.
//
// It is one client for every link preview and web push: a transport made
// per call kept its idle connections, with no timeout, until collected.
// Idle connections close after a minute and a half, a couple per host.
// Callers must not modify it; a caller that needs its own redirect rule
// sets it on a copy.
var PublicClient = sync.OnceValue(func() *http.Client {
	d := &net.Dialer{
		Timeout: 5 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return ErrDenied
			}
			if ip := net.ParseIP(host); ip == nil || !publicIP(ip) {
				return ErrDenied
			}
			return nil
		},
	}
	return &http.Client{
		Timeout: 6 * time.Second,
		Transport: &http.Transport{
			Proxy:               nil,
			DialContext:         d.DialContext,
			TLSHandshakeTimeout: 5 * time.Second,
			IdleConnTimeout:     90 * time.Second,
			MaxIdleConns:        16,
			MaxIdleConnsPerHost: 2,
		},
	}
})

func publicIP(ip net.IP) bool { return PublicUnicast(ip) }

// CheckPublicURL is the preview fetcher's guard for any URL fog will dial
// on someone's say-so — a push subscription's endpoint, say: https only
// when https is asked, public addresses only.
//
// A host that doesn't resolve now is let through here: the dial is checked
// again, on the address actually dialed, when fog sends (PublicClient).
func CheckPublicURL(raw string, httpsOnly bool) error {
	u, err := ParsePublicURL(raw, func(host string) ([]string, error) {
		addrs, err := net.LookupHost(host)
		if err != nil {
			return []string{"8.8.8.8"}, nil // unresolvable: judged at dial time
		}
		return addrs, nil
	})
	if err != nil {
		return err
	}
	if httpsOnly && !strings.HasPrefix(u, "https://") {
		return ErrDenied
	}
	return nil
}
