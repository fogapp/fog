package issues

import (
	"context"

	"gitea.lan/matthew/fog/internal/homedns"
	"gitea.lan/matthew/fog/internal/store"
)

// checkNamesNeedInternet: the household has a domain, and nothing at home
// is known to answer its names. They are records in a public zone, so a
// device can look them up only while the Internet works; in an outage
// every app's address stops resolving and passkeys — bound to those
// addresses — stop with them, although everything is running in the next
// room.
//
// Fog's own DNS server closes this. So does a rewrite on a DNS server the
// household already runs, which fog cannot see: the issue says so and is
// cleared by acknowledging it.
func (sc *Scanner) checkNamesNeedInternet(_ context.Context, sn *snapshot) report {
	rep := report{evaluated: []int64{0}}
	if sn.baseDomain == "" || homedns.Load(sc.Store).Enabled {
		return rep
	}
	rep.findings = append(rep.findings, store.IssueFinding{
		Kind: "names-need-internet", Subject: "dns", Severity: "info",
		Title: "App addresses stop working when the Internet is down",
		Detail: "Names under " + sn.baseDomain + " are looked up on the Internet, even from inside the house. When the connection drops, devices can no longer find fog or any app by name, and nobody can sign in with a passkey, though the apps themselves keep running. " +
			"Devices that used a name in the last day may keep working for a while; anything else fails until the Internet is back.",
		Fix: "Turn on Settings → Network → DNS and point the router at this server, and fog answers those names itself. " +
			"If the house already has its own DNS server, add two rewrites there instead — " + sn.baseDomain + " and *." + sn.baseDomain + ", both to this server's address — and acknowledge this.",
		FixURL: "/settings/network/dns",
	})
	return rep
}
