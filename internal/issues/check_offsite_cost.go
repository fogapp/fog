// Offsite cost checks: what a target is billing for that no backup needs
// any more. Retention hides a superseded backup piece rather than deleting
// it, and the provider keeps — and bills — a hidden piece until the
// bucket's lifecycle rule expires it. Two things make that pile grow: a
// bucket with no rule, which keeps every hidden piece forever, and a
// folder that changes a great deal every night, each night's version
// uploaded and then hidden in turn.
package issues

import (
	"context"
	"fmt"
	"strings"
	"time"

	"gitea.lan/matthew/fog/internal/offsite"
	"gitea.lan/matthew/fog/internal/store"
)

// Hidden storage worth an issue: more than hiddenHighRatio times what a
// target stores, and at least hiddenHighFloor (a small locker's tidy-up is
// not news).
const (
	hiddenHighRatio = 2
	hiddenHighFloor = 50 << 30
	// churnWindow is how far back the report looks for what is changing.
	churnWindow = 7 * 24 * time.Hour
)

// checkOffsiteLifecycle: a Backblaze bucket whose lifecycle rule keeps
// hidden files forever. Read by the nightly sync; a bucket whose rule
// was never read (another provider, a failed read) says nothing.
func (sc *Scanner) checkOffsiteLifecycle(_ context.Context, sn *snapshot) report {
	rep := report{evaluated: []int64{0}}
	for _, t := range sn.offsiteTargets {
		if t.Role != "active" {
			continue
		}
		days, ok := offsite.Lifecycle(sc.Store, t.Name)
		if !ok || days > 0 {
			continue
		}
		want := offsite.B2HiddenDays(offsite.ReadPolicy(sc.Store))
		rep.findings = append(rep.findings, store.IssueFinding{
			Kind: "offsite-lifecycle", Subject: t.Name, Severity: "warning",
			Title:  fmt.Sprintf("Offsite target %s keeps every old backup forever", t.Name),
			Detail: fmt.Sprintf("The bucket %s has no lifecycle rule, so Backblaze never deletes a hidden file. Every backup piece retention lets go stays, and is billed, for good: the bill only grows.", t.Bucket),
			Fix:    fmt.Sprintf("In Backblaze's console, open Buckets › %s › Lifecycle Settings and choose \"Keep prior versions for this number of days\": %d. Fog's retention lock still protects every backup it keeps; fog's key can't change bucket settings itself.", t.Bucket, want),
			FixURL: "/settings/storage/offsite",
		})
	}
	return rep
}

// checkOffsiteHiddenHigh: a target billing for far more hidden storage than
// it stores, named with what has been changing most this week.
func (sc *Scanner) checkOffsiteHiddenHigh(_ context.Context, sn *snapshot) report {
	rep := report{evaluated: []int64{0}}
	totals, err := sc.Store.AllOffsiteCopyTotals()
	if err != nil {
		return report{}
	}
	var churn []store.ChurnSource
	churnRead := false
	for _, t := range sn.offsiteTargets {
		if t.Role != "active" {
			continue
		}
		tt := totals[t.ID]
		if tt.HiddenBytes < hiddenHighFloor || tt.HiddenBytes < hiddenHighRatio*tt.StoredBytes {
			continue
		}
		if !churnRead {
			churn, _ = sc.Store.ChurnSince(sn.now.Add(-churnWindow).UTC().Format(time.RFC3339))
			churnRead = true
		}
		f := store.IssueFinding{
			Kind: "offsite-hidden-high", Subject: t.Name, Severity: "warning",
			Title:  fmt.Sprintf("Offsite target %s bills for %s of old backups", t.Name, humanBytes(tt.HiddenBytes)),
			FixURL: "/settings/storage/offsite",
		}
		var d strings.Builder
		fmt.Fprintf(&d, "%s holds %s of backups fog keeps and %s hidden: pieces retention let go, which the provider bills until its lifecycle rule deletes them.",
			t.Name, humanBytes(tt.StoredBytes), humanBytes(tt.HiddenBytes))
		if t.PricePerTB > 0 {
			fmt.Fprintf(&d, " At $%.2f a TB that is about $%.2f of each month's $%.2f.",
				t.PricePerTB, float64(tt.HiddenBytes)/1e12*t.PricePerTB, float64(tt.HiddenBytes+tt.StoredBytes)/1e12*t.PricePerTB)
		}
		d.WriteString(" It grows with what changes each night")
		if top := topChurn(churn, 3); top != "" {
			d.WriteString(". This week most of it came from " + top)
		}
		d.WriteString(".")
		f.Detail = d.String()
		f.Fix = "A folder an app can rebuild (a cache, thumbnails, transcodes) shouldn't be backed up: give its volume class: cache in the app's spec, or exclude it in Drive. The hidden copies already there go once the bucket's lifecycle rule expires them."
		if days, ok := offsite.Lifecycle(sc.Store, t.Name); ok && days > 0 {
			f.Fix += fmt.Sprintf(" This bucket's rule deletes them %d days after they're hidden.", days)
		}
		rep.findings = append(rep.findings, f)
	}
	return rep
}

// topChurn names the n sources that added most: "Apps/Stream/cache
// (612 GB), stream's backups (61 GB)".
func topChurn(churn []store.ChurnSource, n int) string {
	var parts []string
	for _, c := range churn {
		if len(parts) == n {
			break
		}
		name := c.Name
		if c.Kind == "app" {
			name = c.Name + "'s own backups"
		}
		parts = append(parts, fmt.Sprintf("%s (%s)", name, humanBytes(c.Bytes)))
	}
	return strings.Join(parts, ", ")
}
