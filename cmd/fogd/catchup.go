package main

import (
	"context"
	"fmt"
	"time"

	"gitea.lan/matthew/fog/internal/connectivity"
	"gitea.lan/matthew/fog/internal/store"
)

// catchUpGap is the pause between steps of the catch-up run, so they do
// not compete for a link that has only just come back.
const catchUpGap = 3 * time.Second

// catchUp is the run that follows an outage (connectivity.Monitor.CatchUp).
// Each step is kicked here, not left to its own next tick, and the order is
// the point: what protects the household first, bulk transfers last.
//
// ctx ends if the connection drops again. The run then stops where it is,
// and the next return starts it from the top: every step is safe to repeat.
// The state reads "catching up" until this returns; the monitor then closes
// the outage and takes its notice down.
func (d *daemon) catchUp(ctx context.Context, outage store.Outage) {
	steps := []struct {
		name string
		run  func(context.Context)
	}{
		// 1. Names and reach: the DNS record may be stale, and the ways in
		// from outside may have given up.
		{"names and reach", func(ctx context.Context) {
			d.dns.Kick()
			d.vpnMgr.Refresh()
			// A binary whose download failed during the outage is not
			// retried by its supervisor; start it again.
			if st := d.tun.Status(); st.InstallError != "" && st.TokenConfigured {
				if err := d.tun.Start(); err != nil {
					d.log.Warn("catch-up: restarting the tunnel", "err", err)
				}
			}
			if st := d.vpnMgr.Status(); st.InstallError != "" {
				if err := d.vpnMgr.Start(false); err != nil {
					d.log.Warn("catch-up: restarting away access", "err", err)
				}
			}
		}},
		// 2. Alerts: one summary, then what was raised meanwhile.
		{"alerts", func(ctx context.Context) {
			sent, err := d.notifier.Flush(ctx, func(held int) (string, string) { return outageSummary(outage, held, time.Now()) })
			if err != nil {
				d.log.Warn("catch-up: sending held alerts", "sent", sent, "err", err)
			}
		}},
		// 3. Security state: sign-outs and account changes owed to apps.
		{"sign-outs and accounts", func(ctx context.Context) {
			d.api.DeliverLogouts(ctx)
			d.api.Provision(ctx)
		}},
		// 4. Offsite protection: rewrap, probe, upload the backlog, verify.
		{"offsite backups", d.off.CatchUp},
		// 5. Peers.
		{"other households", func(ctx context.Context) {
			d.fedSvc.HeartbeatAll(ctx)
			d.ffed.Resume()
			d.flareFwd.Flush(ctx)
			d.feedbackFwd.Flush(ctx)
		}},
		// 6. Updates, last: auto-update policies act on this fresh check
		// and on nothing older.
		{"updates", func(ctx context.Context) {
			d.updater.Check(ctx)
			d.upd.CheckAll(ctx, true)
			d.api.WakeCatalogs()
		}},
	}
	began := time.Now()
	for i, s := range steps {
		if i > 0 {
			select {
			case <-ctx.Done():
			case <-time.After(catchUpGap):
			}
		}
		if ctx.Err() != nil {
			d.log.Warn("catch-up stopped: the Internet went again", "at", s.name)
			return
		}
		at := time.Now()
		s.run(ctx)
		d.log.Info("catch-up", "step", s.name, "took", time.Since(at).Truncate(time.Millisecond).String())
	}
	d.log.Info("catch-up finished", "took", time.Since(began).Truncate(time.Second).String())
}

// outageSummary is the one push that opens the flush of held alerts: when
// the Internet was down, and how many alerts follow. With none held it is
// still sent — a household that noticed the outage is told it is over.
func outageSummary(outage store.Outage, held int, now time.Time) (title, body string) {
	title = "The Internet is back"
	body = fmt.Sprintf("It was unreachable from %s to %s.",
		connectivity.Clock(outage.StartedAt, now, time.Local), now.In(time.Local).Format("15:04"))
	switch held {
	case 0:
		body += " Nothing needed your attention meanwhile."
	case 1:
		body += " 1 alert was raised meanwhile and follows."
	default:
		body += fmt.Sprintf(" %d alerts were raised meanwhile and follow, oldest first.", held)
	}
	return title, body + " Fog is catching up on updates and offsite backups."
}
