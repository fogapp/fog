package issues

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// A certificate two weeks from its end is in the Inbox before anything
// breaks; one a month out is not; and no answer from the proxy is no
// evidence either way.
func TestCertificateExpiring(t *testing.T) {
	now := time.Date(2026, 11, 12, 12, 0, 0, 0, time.UTC)
	run := func(domain string, notAfter time.Time, err error) report {
		sc := &Scanner{CertExpiry: func(_ context.Context, host string) (time.Time, error) {
			if host != "fog."+domain {
				t.Errorf("asked for %q", host)
			}
			return notAfter, err
		}}
		return sc.checkCertificateExpiring(context.Background(), &snapshot{now: now, baseDomain: domain})
	}
	if rep := run("home.example", now.Add(40*24*time.Hour), nil); len(rep.findings) != 0 || len(rep.evaluated) != 1 {
		t.Fatalf("a healthy certificate: %+v", rep)
	}
	for _, tc := range []struct {
		left            time.Duration
		severity, title string
	}{
		{10 * 24 * time.Hour, "warning", "expires in 10 days"},
		{2 * 24 * time.Hour, "critical", "expires in 2 days"},
		{5 * time.Hour, "critical", "expires within a day"},
		{-time.Hour, "critical", "has expired"},
	} {
		rep := run("home.example", now.Add(tc.left), nil)
		if len(rep.findings) != 1 || rep.findings[0].Severity != tc.severity || !strings.Contains(rep.findings[0].Title, tc.title) {
			t.Errorf("%s left: %+v", tc.left, rep.findings)
		}
	}
	if rep := run("home.example", time.Time{}, errors.New("connection refused")); len(rep.findings) != 0 || len(rep.evaluated) != 0 {
		t.Fatalf("no answer from the proxy must neither file nor resolve: %+v", rep)
	}
	if rep := run("", time.Time{}, errors.New("unused")); len(rep.findings) != 0 || len(rep.evaluated) != 1 {
		t.Fatalf("no domain: %+v", rep)
	}
}
