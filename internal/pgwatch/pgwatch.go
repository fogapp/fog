// Package pgwatch watches the shared Postgres (fog-postgres) and keeps the
// record of when it could not be reached.
//
// When the cluster goes away — fog recreates it for a new setting, the
// major upgrade swaps it, or it falls over on its own — every
// database-backed app reports the lost connection at once: a hundred error
// groups for one event, none of them the app's fault. The watcher turns
// that into one outage. Flare asks it whether an app's lost-connection
// error falls inside one (Covering) and, if so, counts the error under it
// (Absorb) instead of filing it; the household is told once, about the
// outage, and only when fog did not bring it about itself.
package pgwatch

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"gitea.lan/matthew/fog/internal/connectivity"
	"gitea.lan/matthew/fog/internal/dockerx"
	"gitea.lan/matthew/fog/internal/pg"
	"gitea.lan/matthew/fog/internal/store"
)

const (
	// Interval is how often the watcher looks at the cluster.
	Interval = 5 * time.Second
	// Lead moves an outage's start earlier when judging an error: apps
	// see the cluster go a few seconds before the watcher's next look, and
	// Docker reports a container that is shutting down as running.
	Lead = 30 * time.Second
	// Grace moves an outage's end later: apps keep reporting failed
	// reconnects, and finishing jobs that lost their connection, for a
	// while after the cluster is back.
	Grace = 2 * time.Minute
	// AlertAfter is how long an outage fog did not cause lasts before the
	// household is told while it is still going on. A crash that Docker's
	// restart policy has the cluster back from in seconds is reported
	// once, after the fact, not twice.
	AlertAfter = time.Minute
	// lookEvery throttles the looks Covering takes between the loop's own.
	lookEvery = 2 * time.Second
	// plannedSlack is how long after fog finishes changing the cluster an
	// outage that begins still counts as its doing: the container exits a
	// moment after compose returns.
	plannedSlack = 30 * time.Second
)

// NoticeKind is the Inbox notice for an outage fog did not cause: raised
// while it lasts, rewritten into a summary when it ends.
const NoticeKind = "postgres-outage"

// EventType is the event-stream type of a change in the cluster's state.
const EventType = "fog.postgres"

// settingStartedAt remembers the container start the watcher last saw, so
// a restart while fogd was stopped is still noticed.
const settingStartedAt = "pgwatch_started_at"

// Reading is one look at the cluster.
type Reading struct {
	Found     bool      // the container exists
	Up        bool      // running, and its health check passing
	StartedAt time.Time // when the container last started
}

// Watcher keeps the outage record. Its zero value is not usable: Store is
// required, and Docker or Probe.
type Watcher struct {
	Store  *store.Store
	Docker *dockerx.Client
	Log    *slog.Logger
	// Notify pushes to the household's phones (notify.Notifier.Send).
	Notify func(title, msg string, ok bool)
	// Publish puts a change of state on the event stream.
	Publish func(state string, data map[string]any)
	// Probe looks at the cluster; nil inspects fog-postgres through Docker.
	Probe func(ctx context.Context) (Reading, error)
	// Now is the clock; nil is time.Now.
	Now func() time.Time
	// Loc formats times for the household; nil is the machine's zone.
	Loc *time.Location

	mu        sync.Mutex
	spans     []span
	known     bool      // the cluster has been seen up, now or before fogd started
	lastStart time.Time // the container start last seen up
	lastUpAt  time.Time // the last look that found it up
	lastLook  time.Time
	alerted   bool // the still-going notice for the open outage is up
	summaries []summary
}

// span is a stretch fog was changing the cluster itself.
type span struct {
	reason     string
	start, end time.Time // end zero while it lasts
}

// summary is an outage whose notice waits for the errors to stop arriving.
type summary struct {
	id  int64
	due time.Time
}

// Expect marks the start of something fog does to the cluster that may
// take it down; the returned func marks the end. An outage that begins in
// between, or just after, is planned: recorded, and errors counted under
// it, but nobody told.
func (w *Watcher) Expect(reason string) (done func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	start := w.now()
	w.spans = append(w.spans, span{reason: reason, start: start})
	return func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		for j := range w.spans {
			if w.spans[j].start.Equal(start) && w.spans[j].reason == reason && w.spans[j].end.IsZero() {
				w.spans[j].end = w.now()
				return
			}
		}
	}
}

// planned is the reason of the span overlapping [from, to], if any. Caller
// holds mu.
func (w *Watcher) planned(from, to time.Time) (string, bool) {
	for _, s := range w.spans {
		end := s.end
		if end.IsZero() {
			end = to
		} else {
			end = end.Add(plannedSlack)
		}
		if !s.start.After(to) && !end.Before(from) {
			return s.reason, true
		}
	}
	return "", false
}

// Loop looks at the cluster every Interval until ctx ends.
func (w *Watcher) Loop(ctx context.Context) {
	t := time.NewTicker(Interval)
	defer t.Stop()
	for {
		w.Look(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Look takes one look at the cluster and brings the record up to date.
func (w *Watcher) Look(ctx context.Context) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.look(ctx)
}

// Covering is the outage at falls within (Lead before its start to Grace
// after its end), for flare. With none on record it takes a fresh look
// first, at most every couple of seconds, so the first errors of an
// outage find it.
func (w *Watcher) Covering(at time.Time) (int64, bool) {
	if o, ok, err := w.Store.PGOutageCovering(at, Lead, Grace); err == nil && ok {
		return o.ID, true
	}
	w.mu.Lock()
	if w.now().Sub(w.lastLook) >= lookEvery {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		w.look(ctx)
		cancel()
	}
	w.mu.Unlock()
	o, ok, err := w.Store.PGOutageCovering(at, Lead, Grace)
	if err != nil {
		w.log().Warn("pgwatch: reading outages", "err", err)
		return 0, false
	}
	return o.ID, ok
}

// Absorb counts one of app's errors under the outage.
func (w *Watcher) Absorb(id int64, app string) {
	if err := w.Store.AbsorbPGOutageError(id, app); err != nil {
		w.log().Warn("pgwatch: counting an error under an outage", "outage", id, "app", app, "err", err)
	}
}

// look is Look with mu held.
func (w *Watcher) look(ctx context.Context) {
	now := w.now()
	w.lastLook = now
	defer w.flushSummaries(now)
	r, err := w.probe(ctx)
	if err != nil {
		// Docker itself didn't answer: that says nothing about Postgres.
		return
	}
	if !w.known {
		w.recall(r, now)
	}
	if !r.Up {
		if w.known {
			w.down(now)
		}
		return
	}
	w.up(r, now)
}

// recall, on the first look since fogd started, picks up where the last
// fogd left off: the start it last saw. A later start means the cluster
// restarted while nobody was watching — a reboot, or fog's own upgrade —
// and that is filed, as planned, so the errors the apps raised as they
// came back are counted under it.
func (w *Watcher) recall(r Reading, now time.Time) {
	v, _ := w.Store.GetSetting(settingStartedAt)
	before, err := time.Parse(time.RFC3339Nano, v)
	if err != nil {
		if r.Up {
			w.known = true
		}
		return
	}
	w.known = true
	w.lastStart = before
	if r.Up && r.StartedAt.After(before) {
		end := r.StartedAt.Add(Lead)
		if end.After(now) {
			end = now
		}
		if _, err := w.Store.RecordPGOutage(r.StartedAt.Add(-time.Minute), end, true, "restarted while fog was stopped"); err != nil {
			w.log().Warn("pgwatch: recording an outage", "err", err)
		}
		// Filed: the look that follows must not take it for a restart
		// between two looks and file it again.
		w.remember(r.StartedAt)
	}
}

// remember keeps the container start the watcher has accounted for.
func (w *Watcher) remember(started time.Time) {
	if started.Equal(w.lastStart) {
		return
	}
	w.lastStart = started
	if err := w.Store.SetSetting(settingStartedAt, started.UTC().Format(time.RFC3339Nano)); err != nil {
		w.log().Warn("pgwatch: remembering the cluster's start", "err", err)
	}
}

func (w *Watcher) down(now time.Time) {
	reason, planned := w.planned(now, now)
	o, opened, err := w.Store.BeginPGOutage(now, planned, reason)
	if err != nil {
		w.log().Warn("pgwatch: recording an outage", "err", err)
		return
	}
	if opened {
		w.alerted = false
		w.log().Warn("postgres unreachable", "planned", planned, "reason", reason)
		w.publish("down", o)
	}
	start, _ := time.Parse(time.RFC3339, o.StartedAt)
	if !o.Planned && !w.alerted && now.Sub(start) >= AlertAfter {
		w.alerted = true
		title := "Postgres has been unreachable since " + connectivity.Clock(o.StartedAt, now, w.loc())
		body := "Every app that keeps its data in fog's shared Postgres is failing until it is back. " +
			"Fog didn't stop it, and Docker hasn't brought it back yet.\n\n" + whereToLook
		if err := w.Store.CreateNotice(NoticeKind, "", title, body); err != nil {
			w.log().Warn("pgwatch: raising the notice", "err", err)
		}
		w.notify(title, "Every database-backed app is failing until it is back.", false)
	}
}

func (w *Watcher) up(r Reading, now time.Time) {
	switch o, ok, err := w.Store.EndPGOutage(now); {
	case err != nil:
		w.log().Warn("pgwatch: closing an outage", "err", err)
	case ok:
		w.ended(o, now)
	case w.known && !w.lastStart.IsZero() && r.StartedAt.After(w.lastStart):
		// It restarted between two looks: down and back before either saw it.
		from := w.lastUpAt
		if from.IsZero() || from.After(r.StartedAt) {
			from = r.StartedAt.Add(-Interval)
		}
		reason, planned := w.planned(from, now)
		o, err := w.Store.RecordPGOutage(from, now, planned, reason)
		if err != nil {
			w.log().Warn("pgwatch: recording an outage", "err", err)
			break
		}
		w.publish("down", o)
		w.ended(o, now)
	}
	w.known = true
	w.lastUpAt = now
	w.remember(r.StartedAt)
	w.pruneSpans(now)
}

// ended is an outage just over. One fog didn't cause gets its notice once
// the errors have had Grace to arrive, so the counts in it are whole.
func (w *Watcher) ended(o store.PGOutage, now time.Time) {
	w.log().Info("postgres reachable again", "since", o.StartedAt, "planned", o.Planned)
	w.publish("up", o)
	if !o.Planned {
		w.summaries = append(w.summaries, summary{id: o.ID, due: now.Add(Grace)})
	}
	w.alerted = false
}

func (w *Watcher) flushSummaries(now time.Time) {
	kept := w.summaries[:0]
	for _, s := range w.summaries {
		if now.Before(s.due) {
			kept = append(kept, s)
			continue
		}
		w.summarize(s.id, now)
	}
	w.summaries = kept
}

func (w *Watcher) summarize(id int64, now time.Time) {
	list, err := w.Store.RecentPGOutages(20)
	if err != nil {
		return
	}
	for _, o := range list {
		if o.ID != id {
			continue
		}
		title, body := Summary(o, now, w.loc())
		if err := w.Store.CreateNotice(NoticeKind, "", title, body); err != nil {
			w.log().Warn("pgwatch: raising the notice", "err", err)
		}
		w.notify(title, firstLine(body), false)
		return
	}
}

// Summary is the notice for an outage that has ended.
func Summary(o store.PGOutage, now time.Time, loc *time.Location) (title, body string) {
	start, _ := time.Parse(time.RFC3339, o.StartedAt)
	end, _ := time.Parse(time.RFC3339, o.EndedAt)
	title = fmt.Sprintf("Postgres was unreachable for %s, from %s", Duration(end.Sub(start)), connectivity.Clock(o.StartedAt, now, loc))
	var b strings.Builder
	b.WriteString("Fog didn't stop it; it came back on its own.")
	if n := o.Absorbed(); n > 0 {
		apps := make([]string, 0, len(o.Errors))
		for a := range o.Errors {
			apps = append(apps, a)
		}
		sort.Slice(apps, func(i, j int) bool {
			return o.Errors[apps[i]] > o.Errors[apps[j]] || o.Errors[apps[i]] == o.Errors[apps[j]] && apps[i] < apps[j]
		})
		parts := make([]string, len(apps))
		for i, a := range apps {
			parts[i] = fmt.Sprintf("%s %d", a, o.Errors[a])
		}
		fmt.Fprintf(&b, " The apps' lost-connection errors from then are counted here rather than on the Errors tab: %d in all (%s).", n, strings.Join(parts, ", "))
	}
	b.WriteString("\n\n" + whereToLook)
	return title, b.String()
}

const whereToLook = "Where to look: the container's log (docker logs fog-postgres) for why it stopped, " +
	"and the host's memory — a cluster the kernel killed for memory restarts like this. " +
	"Settings › Storage › Database lists every outage."

// Duration is a length of time as a person says it: "40s", "2m 10s", "1h 5m".
func Duration(d time.Duration) string {
	d = d.Round(time.Second)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		m, s := int(d.Minutes()), int(d.Seconds())%60
		if s == 0 {
			return fmt.Sprintf("%dm", m)
		}
		return fmt.Sprintf("%dm %ds", m, s)
	}
	h, m := int(d.Hours()), int(d.Minutes())%60
	if m == 0 {
		return fmt.Sprintf("%dh", h)
	}
	return fmt.Sprintf("%dh %dm", h, m)
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// pruneSpans drops spans long over. Caller holds mu.
func (w *Watcher) pruneSpans(now time.Time) {
	kept := w.spans[:0]
	for _, s := range w.spans {
		if s.end.IsZero() || now.Sub(s.end) < 10*time.Minute {
			kept = append(kept, s)
		}
	}
	w.spans = kept
}

func (w *Watcher) probe(ctx context.Context) (Reading, error) {
	if w.Probe != nil {
		return w.Probe(ctx)
	}
	if w.Docker == nil {
		return Reading{}, fmt.Errorf("no docker client")
	}
	d, err := w.Docker.Inspect(ctx, pg.ContainerName)
	if dockerx.IsNotFound(err) {
		return Reading{}, nil
	}
	if err != nil {
		return Reading{}, err
	}
	r := Reading{Found: true}
	r.StartedAt, _ = time.Parse(time.RFC3339Nano, d.State.StartedAt)
	r.Up = d.State.Running && !d.State.Restarting && (d.State.Health == nil || d.State.Health.Status == "healthy")
	return r, nil
}

func (w *Watcher) publish(state string, o store.PGOutage) {
	if w.Publish == nil {
		return
	}
	data := map[string]any{"key": "fog:postgres", "state": state, "since": o.StartedAt, "planned": o.Planned}
	if o.EndedAt != "" {
		data["until"] = o.EndedAt
	}
	if o.Reason != "" {
		data["reason"] = o.Reason
	}
	w.Publish(state, data)
}

func (w *Watcher) notify(title, msg string, ok bool) {
	if w.Notify != nil {
		w.Notify(title, msg, ok)
	}
}

func (w *Watcher) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}

func (w *Watcher) loc() *time.Location {
	if w.Loc != nil {
		return w.Loc
	}
	return time.Local
}

func (w *Watcher) log() *slog.Logger {
	if w.Log != nil {
		return w.Log
	}
	return slog.Default()
}
