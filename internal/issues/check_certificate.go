package issues

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"time"

	"gitea.lan/matthew/fog/internal/store"
)

// certWarnBefore is how long before the wildcard certificate expires the
// Inbox says so. The proxy renews with a month to spare, so a certificate
// this close to its end means renewal has been failing for weeks — most
// often because the DNS provider cannot be reached or its token stopped
// working. Two weeks is time to fix either, where a surprise on the day is
// every app in the house refusing to load.
const certWarnBefore = 14 * 24 * time.Hour

// checkCertificateExpiring reads the certificate the proxy serves for
// fog.<domain> — by asking the proxy on this machine, so it sees exactly
// what a browser would — and files an issue when it is close to expiring.
// No domain, no proxy or no answer is no evidence, and files nothing.
func (sc *Scanner) checkCertificateExpiring(ctx context.Context, sn *snapshot) report {
	if sn.baseDomain == "" {
		return report{evaluated: []int64{0}}
	}
	host := "fog." + sn.baseDomain
	expiry := sc.CertExpiry
	if expiry == nil {
		expiry = servedCertExpiry
	}
	notAfter, err := expiry(ctx, host)
	if err != nil {
		return report{}
	}
	rep := report{evaluated: []int64{0}}
	left := notAfter.Sub(sn.now)
	if left > certWarnBefore {
		return rep
	}
	severity, title := "warning", fmt.Sprintf("The HTTPS certificate expires in %d days", int(left.Hours()/24))
	switch {
	case left <= 0:
		severity, title = "critical", "The HTTPS certificate has expired"
	case left < 3*24*time.Hour:
		severity = "critical"
		if left < 24*time.Hour {
			title = "The HTTPS certificate expires within a day"
		}
	}
	rep.findings = append(rep.findings, store.IssueFinding{
		Kind: "certificate-expiring", Subject: "certificate", Severity: severity,
		Title: title,
		Detail: fmt.Sprintf("The certificate for *.%s is valid until %s UTC. Fog renews it a month ahead, so reaching this point means renewal has been failing. "+
			"Once it expires, browsers refuse every app under %s and passkeys stop working. Renewal needs the Internet and a working DNS token.",
			sn.baseDomain, notAfter.UTC().Format("2 Jan 2006 15:04"), sn.baseDomain),
		Fix:    "Check that this server can reach the Internet, then open Settings → Network → Domain & HTTPS: the page says whether the DNS token still works, and saving it again makes the proxy retry at once.",
		FixURL: "/settings/network/domain",
	})
	return rep
}

// servedCertExpiry asks the proxy on this machine for host's certificate
// and returns when it expires. The chain is not verified: an expired
// certificate is exactly what this must be able to read.
func servedCertExpiry(ctx context.Context, host string) (time.Time, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	d := tls.Dialer{NetDialer: &net.Dialer{}, Config: &tls.Config{ServerName: host, InsecureSkipVerify: true}}
	c, err := d.DialContext(ctx, "tcp", "127.0.0.1:443")
	if err != nil {
		return time.Time{}, err
	}
	defer c.Close()
	certs := c.(*tls.Conn).ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return time.Time{}, fmt.Errorf("the proxy presented no certificate for %s", host)
	}
	return certs[0].NotAfter, nil
}
