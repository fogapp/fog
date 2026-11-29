package connectivity

import (
	"time"

	"gitea.lan/matthew/fog/internal/store"
)

// The Inbox notices the monitor keeps: one while the Internet is down, one
// while names do not resolve. Each is the single thing the household is
// told, in place of every feature reporting its own symptom.
const (
	NoticeOffline = "internet-unreachable"
	NoticeDNS     = "dns-failing"
)

// Paused is what waits for the Internet, as the notice and the banner list
// it. Kept in one place so the two cannot drift apart.
var Paused = []string{
	"Update checks, for Fog and for apps whose source is on the Internet",
	"The app store's catalogs",
	"Offsite copies of backups, and checks of the copies already there",
	"Keeping the domain's DNS record up to date",
	"Shared folders and messages between households",
	"Notifications to phones: alerts are kept and sent when the Internet is back",
}

// Notices is a subscriber that raises and retracts those notices. local
// formats times for the household; nil uses the machine's zone.
func Notices(st *store.Store, loc *time.Location) func(Change) {
	if loc == nil {
		loc = time.Local
	}
	return func(c Change) {
		switch c.To {
		case Offline:
			st.DismissNoticeByKind(NoticeDNS, "")
			st.CreateNotice(NoticeOffline, "", "The Internet has been unreachable since "+Clock(c.Outage.StartedAt, time.Now(), loc), offlineBody())
		case DNSFailing:
			st.CreateNotice(NoticeDNS, "", "This server can't look up names on the Internet",
				"Addresses on the Internet answer, but names don't resolve, so anything that reaches a service by name is failing: update checks, the app store, offsite backups, notifications. "+
					"The connection itself is up. Check the DNS server this machine uses — on the router, or a DNS filter on the network that has stopped — and it recovers on its own once names resolve.")
		case CatchingUp, Online:
			// Down the moment the Internet is back: the catch-up run can
			// last as long as the backlog of offsite uploads, and "has
			// been unreachable" would be untrue for all of it.
			st.DismissNoticeByKind(NoticeOffline, "")
			st.DismissNoticeByKind(NoticeDNS, "")
		}
	}
}

func offlineBody() string {
	body := "Everything in the house keeps working: apps, Drive, sign-in, and backups to the backup disk.\n\nWaiting for the Internet:\n"
	for _, p := range Paused {
		body += "• " + p + "\n"
	}
	return body + "\nFog looks every 30 seconds and catches up on its own when it returns. If only this server is affected, check its network cable and the router."
}

// Clock is an RFC 3339 time as a person says it: "14:02" today, "Tue
// 14:02" within the week, "3 Nov 14:02" beyond. An unreadable time is
// "some time ago" — the notice still has to be raised.
func Clock(at string, now time.Time, loc *time.Location) string {
	t, err := time.Parse(time.RFC3339, at)
	if err != nil {
		return "some time ago"
	}
	t, now = t.In(loc), now.In(loc)
	switch {
	case t.YearDay() == now.YearDay() && t.Year() == now.Year():
		return t.Format("15:04")
	case now.Sub(t) < 6*24*time.Hour:
		return t.Format("Mon 15:04")
	}
	return t.Format("2 Jan 15:04")
}

// Waiting is the one sentence an action that needs the Internet answers
// with while it is down, in place of a timeout and a raw network error.
const Waiting = "The Internet is unreachable, so this can't be done right now. Fog will catch up on its own when it is back."
