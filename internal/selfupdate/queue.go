package selfupdate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gitea.lan/matthew/fog/internal/selfupdate/release"
)

// A queued update is fog's own update asked for while apps were busy: it
// installs itself the moment nothing is deploying, and until then holds
// back the work fog would otherwise start on its own — auto-updates,
// push-to-deploy, scheduled snapshots — so the wait ends at the next lull
// instead of being pushed back by a deploy fog chose to start. An
// operator's own deploys are not held: they are what the operator asked
// for, and the update simply waits for them too.

// settingQueued holds the queued request (JSON QueueStatus) while one is
// waiting. Kept in the store so a fogd that restarts for any other reason
// is still holding — and still owes the update — when it comes back.
const settingQueued = "update_queued"

const queueFailedNotice = "selfupdate-queue-failed"

// BusyError is Apply's refusal while apps are mid-deploy — the one
// refusal a queued update waits out rather than reports.
type BusyError struct{ Apps []string }

func (e *BusyError) Error() string {
	what, it, finishes := "an app is", "it", "it finishes"
	if len(e.Apps) > 1 {
		what, it, finishes = "apps are", "them", "they finish"
	}
	return fmt.Sprintf("Fog can't update while %s deploying or updating (%s) — restarting fog now would interrupt %s partway through. Try again once %s",
		what, strings.Join(e.Apps, ", "), it, finishes)
}

// QueueStatus is a waiting update, as the UI shows it.
type QueueStatus struct {
	// Version is the release that was newest when it was queued; whatever
	// is newest when the wait ends is what installs.
	Version string `json:"version"`
	By      string `json:"by"`
	Since   string `json:"since"`
	// WaitingOn names the apps still busy (filled on read, not stored).
	WaitingOn []string `json:"waitingOn,omitempty"`
	// LastError is the most recent attempt's failure, while fog is still
	// retrying it (filled on read).
	LastError string `json:"lastError,omitempty"`
}

// Queue asks for the update to install as soon as no app is deploying. It
// refuses what waiting would never fix — local patches, nothing newer —
// so a queued update is one that will happen.
func (u *Updater) Queue(actor string) (*QueueStatus, error) {
	if u.LocalChanges != nil {
		if why := u.LocalChanges(); why != "" {
			return nil, errors.New(why)
		}
	}
	res := u.Cached()
	if !res.UpdateAvailable || res.LatestVersion == "" {
		return nil, fmt.Errorf("there is no newer release to queue — check for updates first")
	}
	if p := u.Queued(); p != nil {
		return p, nil
	}
	q := QueueStatus{Version: res.LatestVersion, By: actor, Since: u.now().UTC().Format(time.RFC3339)}
	b, _ := json.Marshal(q)
	if err := u.Store.SetSetting(settingQueued, string(b)); err != nil {
		return nil, err
	}
	u.Store.Audit(actor, "fogd.update.queue", q.Version, "")
	u.Store.DismissNoticeByKind(queueFailedNotice, "")
	u.mu.Lock()
	u.queueErr, u.queueFails, u.queueGaveUp = "", 0, ""
	u.mu.Unlock()
	u.kickQueue()
	return u.Queued(), nil
}

// Unqueue calls a waiting update off. Nothing to call off is not an error.
func (u *Updater) Unqueue(actor string) error {
	if u.Queued() == nil {
		return nil
	}
	if err := u.Store.DeleteSetting(settingQueued); err != nil {
		return err
	}
	u.Store.Audit(actor, "fogd.update.unqueue", "", "")
	return nil
}

// Queued is the waiting update, nil when there is none.
func (u *Updater) Queued() *QueueStatus {
	q := u.storedQueue()
	if q == nil {
		return nil
	}
	if u.Busy != nil {
		q.WaitingOn = u.Busy()
	}
	u.mu.Lock()
	q.LastError = u.queueErr
	u.mu.Unlock()
	return q
}

func (u *Updater) storedQueue() *QueueStatus {
	if u.Store == nil {
		return nil
	}
	v, err := u.Store.GetSetting(settingQueued)
	if err != nil || v == "" {
		return nil
	}
	var q QueueStatus
	if json.Unmarshal([]byte(v), &q) != nil {
		return nil
	}
	return &q
}

// QueueGaveUp is why the last queued update was given up, "" if it wasn't
// (or another has been queued since). Kept in memory only: the Inbox
// notice is the durable record.
func (u *Updater) QueueGaveUp() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.queueGaveUp
}

// Holding reports whether fog should hold back work it would start on its
// own: an update is queued, waiting for apps to go quiet.
func (u *Updater) Holding() bool { return u.storedQueue() != nil }

func (u *Updater) kickQueue() {
	u.mu.Lock()
	if u.queueKick == nil {
		u.queueKick = make(chan struct{}, 1)
	}
	ch := u.queueKick
	u.mu.Unlock()
	select {
	case ch <- struct{}{}:
	default:
	}
}

// queueMaxFails is how many attempts a queued update gets at failures
// other than "apps are busy" (an unreachable source, a bad download)
// before it is given up and reported.
const queueMaxFails = 3

// QueueLoop installs a queued update once no app is deploying. exitFn is
// Apply's: it ends this process so systemd starts the new binary.
func (u *Updater) QueueLoop(ctx context.Context, exitFn func(int), send func(title, msg string, ok bool)) {
	// A queue that outlived its own update — this fogd is that release or
	// newer — is done.
	if q := u.storedQueue(); q != nil && !release.IsNewer(q.Version, u.current()) {
		u.Store.DeleteSetting(settingQueued)
	}
	u.kickQueue()
	u.mu.Lock()
	kick := u.queueKick
	u.mu.Unlock()
	tick := u.queueTick
	if tick == 0 {
		tick = 5 * time.Second
	}
	t := time.NewTicker(tick)
	defer t.Stop()
	var retryAt time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-kick:
			retryAt = time.Time{}
		}
		q := u.storedQueue()
		if q == nil || u.now().Before(retryAt) {
			continue
		}
		if q.By == AutoActor && !u.AutoEnabled() {
			// Automatic updates were turned off while this one waited.
			u.Store.DeleteSetting(settingQueued)
			continue
		}
		if u.Busy != nil && len(u.Busy()) > 0 {
			continue
		}
		if u.Unreachable != nil && u.Unreachable(u.baseURL()) {
			continue // offline isn't a failure; the queue waits it out too
		}
		err := u.Apply(ctx, func(code int) {
			u.Store.DeleteSetting(settingQueued)
			exitFn(code)
		})
		var busy *BusyError
		switch {
		case err == nil:
			return // exiting
		case errors.As(err, &busy), errors.Is(err, errApplyRunning):
			continue // a deploy (or a manual update) slipped in; wait again
		}
		u.mu.Lock()
		u.queueFails++
		fails := u.queueFails
		u.queueErr = err.Error()
		u.mu.Unlock()
		if fails < queueMaxFails {
			retryAt = u.now().Add(time.Minute)
			continue
		}
		u.Store.DeleteSetting(settingQueued)
		u.mu.Lock()
		u.queueErr, u.queueFails, u.queueGaveUp = "", 0, err.Error()
		u.mu.Unlock()
		const title = "Fog's queued update couldn't be installed"
		body := "Apps went quiet and fog tried to update itself, but the update failed: " + err.Error() +
			"\n\nFog is still running its current version, and automatic deploys and backups have resumed. Try the update again from Settings → Server → Updates."
		if q.By == AutoActor {
			// Left queued-on-sight, the next check would start this over
			// every half hour. It is tried again tomorrow, or when a newer
			// release appears.
			version := q.Version
			if latest := u.Cached().LatestVersion; latest != "" {
				version = latest
			}
			u.autoStandDown(version)
			body += " Automatic updates will try this release again in a day."
		}
		u.Store.CreateNotice(queueFailedNotice, "", title, body)
		if send != nil {
			send(title, err.Error(), false)
		}
	}
}
