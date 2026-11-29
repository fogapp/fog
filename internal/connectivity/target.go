package connectivity

import (
	"net"
	"net/url"
	"strings"
)

// Unreachable reports whether target cannot be reached right now because
// the Internet is down: the state is offline and target is not on the home
// network. It is the question every Internet-bound loop asks before a
// pass, per destination — a git server in the next room, an object store
// on the NAS and a self-hosted ntfy keep working through an outage, and
// pausing them would be an outage fog caused itself.
//
// target is a URL, a host or host:port, or git's user@host:path form. One
// that cannot be read counts as on the Internet.
func (m *Monitor) Unreachable(target string) bool {
	if !m.Offline() {
		return false
	}
	domain := ""
	if m.LocalDomain != nil {
		domain = m.LocalDomain()
	}
	return !Local(target, domain)
}

// Local reports whether target is on the home network: a private, loopback
// or link-local address, a name only a home resolver answers (.lan,
// .local, .home.arpa, .internal, a single label), or a name under domain —
// the household's own, which points at this machine.
func Local(target, domain string) bool {
	host := strings.ToLower(strings.TrimSuffix(hostOf(target), "."))
	if host == "" {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || cgnat.Contains(ip)
	}
	if !strings.Contains(host, ".") {
		return true
	}
	for _, suffix := range []string{".lan", ".local", ".localhost", ".home.arpa", ".internal", ".home", ".localdomain"} {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	domain = strings.ToLower(strings.TrimSuffix(domain, "."))
	return domain != "" && (host == domain || strings.HasSuffix(host, "."+domain))
}

// cgnat is 100.64.0.0/10: carrier-grade NAT, and the range a tailnet
// hands out. An address in it is a peer on the tailnet, reached without
// the public Internet when both ends are at home.
var cgnat = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

// hostOf pulls the host out of the forms a destination is written in.
func hostOf(target string) string {
	target = strings.TrimSpace(target)
	if target == "" {
		return ""
	}
	if strings.Contains(target, "://") {
		u, err := url.Parse(target)
		if err != nil {
			return ""
		}
		return u.Hostname()
	}
	// git's scp-like form: user@host:path.
	if at := strings.Index(target, "@"); at >= 0 {
		rest := target[at+1:]
		if colon := strings.Index(rest, ":"); colon > 0 && !strings.Contains(rest[:colon], "/") {
			return strings.Trim(rest[:colon], "[]")
		}
	}
	if slash := strings.Index(target, "/"); slash >= 0 {
		target = target[:slash]
	}
	if h, _, err := net.SplitHostPort(target); err == nil {
		return h
	}
	return strings.Trim(target, "[]")
}

// ImageRegistry is the registry host an image reference is pulled from:
// its first component when that names a host (it has a dot or a port, or
// is localhost), Docker Hub otherwise.
func ImageRegistry(ref string) string {
	first, _, ok := strings.Cut(ref, "/")
	if ok && (strings.ContainsAny(first, ".:") || first == "localhost") {
		return first
	}
	return "registry-1.docker.io"
}
