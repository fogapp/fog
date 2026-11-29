package homedns

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/miekg/dns"
)

// resolver is one upstream: somewhere a question fog cannot answer itself
// is sent.
type resolver interface {
	exchange(ctx context.Context, req *dns.Msg) (*dns.Msg, error)
	close()
}

// newResolver reads an upstream as Settings writes it:
//
//	9.9.9.9, 9.9.9.9:5353, udp://9.9.9.9   plain DNS, falling back to TCP for a cut answer
//	tcp://9.9.9.9                          plain DNS over TCP
//	tls://1.1.1.1, tls://dns.quad9.net     DNS over TLS, port 853
//	https://1.1.1.1/dns-query              DNS over HTTPS
//
// The encrypted forms are the ones worth choosing: a plain query is
// readable, and alterable, by everything between the house and the
// resolver.
func newResolver(addr string) (resolver, error) {
	addr = strings.TrimSpace(addr)
	if err := validUpstream(addr); err != nil {
		return nil, err
	}
	scheme, rest := "udp", addr
	if i := strings.Index(addr, "://"); i >= 0 {
		scheme, rest = addr[:i], addr[i+3:]
	}
	switch scheme {
	case "https":
		return &dohResolver{url: addr, client: &http.Client{
			Timeout: upstreamTimeout,
			Transport: &http.Transport{
				ForceAttemptHTTP2:   true,
				MaxIdleConnsPerHost: 4,
				IdleConnTimeout:     90 * time.Second,
				TLSHandshakeTimeout: upstreamTimeout,
			},
		}}, nil
	case "tls":
		host := hostOnly(rest)
		return &plainResolver{addr: withPort(rest, "853"), client: &dns.Client{
			Net: "tcp-tls", Timeout: upstreamTimeout, TLSConfig: &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12},
		}}, nil
	case "tcp":
		return &plainResolver{addr: withPort(rest, "53"), client: &dns.Client{Net: "tcp", Timeout: upstreamTimeout}}, nil
	default:
		return &plainResolver{addr: withPort(rest, "53"), fallbackTCP: true,
			client: &dns.Client{Net: "udp", Timeout: upstreamTimeout, UDPSize: 1232}}, nil
	}
}

func hostOnly(hostport string) string {
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		return h
	}
	return strings.Trim(hostport, "[]")
}

func withPort(hostport, port string) string {
	if _, _, err := net.SplitHostPort(hostport); err == nil {
		return hostport
	}
	return net.JoinHostPort(strings.Trim(hostport, "[]"), port)
}

// plainResolver speaks DNS over UDP, TCP or TLS.
type plainResolver struct {
	addr        string
	client      *dns.Client
	fallbackTCP bool // a truncated UDP answer is asked again over TCP
}

func (r *plainResolver) exchange(ctx context.Context, req *dns.Msg) (*dns.Msg, error) {
	resp, _, err := r.client.ExchangeContext(ctx, req, r.addr)
	if err != nil {
		return nil, err
	}
	if resp.Truncated && r.fallbackTCP {
		tcp := *r.client
		tcp.Net = "tcp"
		if full, _, terr := tcp.ExchangeContext(ctx, req, r.addr); terr == nil {
			return full, nil
		}
	}
	return resp, nil
}

func (r *plainResolver) close() {}

// dohResolver speaks DNS over HTTPS (RFC 8484), POSTing the wire message.
type dohResolver struct {
	url    string
	client *http.Client
}

func (r *dohResolver) exchange(ctx context.Context, req *dns.Msg) (*dns.Msg, error) {
	// RFC 8484 asks for id 0, so answers can be cached by HTTP.
	out := req.Copy()
	out.Id = 0
	wire, err := out.Pack()
	if err != nil {
		return nil, err
	}
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, r.url, bytes.NewReader(wire))
	if err != nil {
		return nil, err
	}
	hreq.Header.Set("Content-Type", "application/dns-message")
	hreq.Header.Set("Accept", "application/dns-message")
	res, err := r.client.Do(hreq)
	if err != nil {
		// The error would otherwise carry the URL into every log line.
		var ue *url.Error
		if errors.As(err, &ue) {
			return nil, ue.Err
		}
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the resolver answered HTTP %d", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if err != nil {
		return nil, err
	}
	resp := new(dns.Msg)
	if err := resp.Unpack(body); err != nil {
		return nil, fmt.Errorf("the resolver's answer could not be read: %w", err)
	}
	return resp, nil
}

func (r *dohResolver) close() { r.client.CloseIdleConnections() }
