// Package push reaches one of this household's people where they asked to
// be reached: Web Push to the browsers they subscribed, and their own ntfy
// topic (docs/notify-contract.md). It is fog's, not any one feature's — fog
// tells a person about their own account through it, and an app tells them
// about what is theirs in it through /app/v1/notify.
//
// A notification is words and a link, nothing more. What it says is the
// sender's to choose and to keep free of anything the person would not want
// on a lock screen.
package push

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"

	"gitea.lan/matthew/fog/internal/ipguard"
	"gitea.lan/matthew/fog/internal/neterr"
	"gitea.lan/matthew/fog/internal/store"
	"gitea.lan/matthew/fog/internal/vault"
)

// Prefs is how a person asked to be notified: the keys of their preferences
// (store.PersonPrefs) that are fog's.
type Prefs struct {
	// DND is a daily quiet window in the person's local time ("22:00"–"07:00").
	DND DND `json:"dnd"`
	// NtfyTopic: a personal ntfy topic on the household's ntfy server.
	NtfyTopic string `json:"ntfyTopic"`
	// PushEnabled: deliver Web Push to this person's subscribed browsers.
	PushEnabled bool `json:"pushEnabled"`
}

// DND is a daily quiet window.
type DND struct {
	Enabled bool   `json:"enabled"`
	Start   string `json:"start"`
	End     string `json:"end"`
	TZ      string `json:"tz"`
}

// ParsePrefs reads the notification keys out of a preferences object.
func ParsePrefs(s string) Prefs {
	var p Prefs
	if s != "" {
		json.Unmarshal([]byte(s), &p)
	}
	return p
}

// JSON is the preferences as the patch store.MergePersonPrefs takes.
func (p Prefs) JSON() string {
	b, _ := json.Marshal(p)
	return string(b)
}

// Quiet says whether now falls inside the DND window.
func (p Prefs) Quiet(now time.Time) bool {
	if !p.DND.Enabled || p.DND.Start == "" || p.DND.End == "" {
		return false
	}
	loc := time.Local
	if p.DND.TZ != "" {
		if l, err := time.LoadLocation(p.DND.TZ); err == nil {
			loc = l
		}
	}
	t := now.In(loc)
	cur := t.Hour()*60 + t.Minute()
	start, ok1 := hhmm(p.DND.Start)
	end, ok2 := hhmm(p.DND.End)
	if !ok1 || !ok2 {
		return false
	}
	if start <= end {
		return cur >= start && cur < end
	}
	return cur >= start || cur < end // crosses midnight
}

func hhmm(s string) (int, bool) {
	var h, m int
	if _, err := fmt.Sscanf(s, "%d:%d", &h, &m); err != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}

// Notification is what a person is shown, and what the browser's service
// worker receives.
type Notification struct {
	Title string `json:"title"`
	Body  string `json:"body,omitempty"`
	// URL is where tapping it goes: a path on fog, or an absolute https URL
	// of an app here. The sender vouches for it.
	URL string `json:"url,omitempty"`
	// Tag groups notifications: a newer one with the same tag replaces the
	// older on the person's screen.
	Tag string `json:"tag,omitempty"`
	// Urgent is not held back by the person's quiet hours. For what is
	// addressed to them by name, or is about their security.
	Urgent bool `json:"-"`
}

// Sender delivers notifications. Sends are swappable for tests.
type Sender struct {
	Store *store.Store
	Vault *vault.Vault
	Log   *slog.Logger
	// Household names this fog in the VAPID subscriber claim.
	Household func() string
	// Ntfy sends one ntfy notification to a topic; nil disables.
	Ntfy func(topic, title, body string)
	// SendPush is the Web Push transport; the default speaks RFC 8291 via
	// webpush-go. Tests replace it.
	SendPush func(sub store.PushSub, payload []byte) error
	// Offline, when set, reports that the Internet is down
	// (connectivity.Monitor.Offline): no push is attempted.
	Offline func() bool

	// vapidMu guards the keypair: pushes go out on their own goroutines,
	// and two minting at once would each store a different pair, breaking
	// every subscription made against the loser.
	vapidMu                   sync.Mutex
	vapidPublic, vapidPrivate string
}

// SecretVAPID is the vault secret holding the VAPID keypair. The name is
// older than push itself; renaming it would orphan every subscription.
const SecretVAPID = "_chat_vapid"

// VAPIDPublicKey returns (minting on first use) the public key browsers
// subscribe with.
func (n *Sender) VAPIDPublicKey() (string, error) {
	pub, _, err := n.vapidKeys()
	return pub, err
}

// vapidKeys loads, or on first use mints and stores, the VAPID keypair.
func (n *Sender) vapidKeys() (public, private string, err error) {
	n.vapidMu.Lock()
	defer n.vapidMu.Unlock()
	if n.vapidPublic != "" {
		return n.vapidPublic, n.vapidPrivate, nil
	}
	secrets := vault.Secrets{Store: n.Store, Vault: n.Vault}
	pt, err := secrets.GetOrMint(0, SecretVAPID, mintVAPID)
	if err != nil {
		return "", "", err
	}
	var k struct{ Public, Private string }
	if json.Unmarshal([]byte(pt), &k) != nil || k.Public == "" {
		// An unreadable pair is replaced: subscriptions made against it
		// can't be served anyway.
		if pt, err = mintVAPID(); err != nil {
			return "", "", err
		}
		if err := secrets.Put(0, SecretVAPID, pt); err != nil {
			return "", "", err
		}
		json.Unmarshal([]byte(pt), &k)
	}
	n.vapidPublic, n.vapidPrivate = k.Public, k.Private
	return k.Public, k.Private, nil
}

// mintVAPID makes a fresh keypair, as the JSON the vault secret holds.
func mintVAPID() (string, error) {
	priv, pub, err := webpush.GenerateVAPIDKeys()
	if err != nil {
		return "", err
	}
	raw, _ := json.Marshal(struct{ Public, Private string }{pub, priv})
	return string(raw), nil
}

// ErrSubscriptionGone: the push service says the subscription no longer
// exists; the transport returns it so the row is dropped.
var ErrSubscriptionGone = errors.New("subscription gone")

func (n *Sender) defaultPush(sub store.PushSub, payload []byte) error {
	if err := ipguard.CheckPublicURL(sub.Endpoint, true); err != nil {
		if errors.Is(err, ipguard.ErrResolution) {
			return err // the lookup failed, which the network can do on its own
		}
		return ErrSubscriptionGone
	}
	pub, priv, err := n.vapidKeys()
	if err != nil {
		return err
	}
	household := ""
	if n.Household != nil {
		household = strings.TrimSpace(n.Household())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resp, err := webpush.SendNotificationWithContext(ctx, payload, &webpush.Subscription{Endpoint: sub.Endpoint, Keys: webpush.Keys{Auth: sub.Auth, P256dh: sub.P256dh}}, &webpush.Options{
		Subscriber:      "mailto:fog@" + household,
		VAPIDPublicKey:  pub,
		VAPIDPrivateKey: priv,
		TTL:             3600,
		Urgency:         webpush.UrgencyNormal,
		// The endpoint is the subscriber's to choose: fog dials it only on
		// a public address, checked again on the address actually dialed.
		HTTPClient: ipguard.PublicClient(),
	})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusGone || resp.StatusCode == http.StatusNotFound {
		return ErrSubscriptionGone
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("push endpoint answered %d", resp.StatusCode)
	}
	return nil
}

// Notify tells one of this household's people (ref: a uid or handle)
// something, through the channels they chose. It reports whether any
// channel was tried.
func (n *Sender) Notify(ref string, note Notification) bool {
	return n.NotifyEach([]string{ref}, func(string) (Notification, bool) { return note, true }) > 0
}

// NotifyEach tells several people at once — one read of them all — each
// what the callback says for their ref (false: nothing). A person inside
// their quiet hours is told only what is urgent. It returns how many had a
// channel tried.
func (n *Sender) NotifyEach(refs []string, each func(ref string) (Notification, bool)) int {
	if len(refs) == 0 {
		return 0
	}
	people, err := n.Store.NotifyRecipients(refs)
	if err != nil {
		return 0
	}
	now := time.Now()
	tried := 0
	for _, ref := range refs {
		person, ok := people[ref]
		if !ok {
			continue
		}
		note, ok := each(ref)
		if !ok {
			continue
		}
		prefs := ParsePrefs(person.Prefs)
		if !note.Urgent && prefs.Quiet(now) {
			continue
		}
		reached := false
		if prefs.PushEnabled && len(person.Subs) > 0 {
			payload, _ := json.Marshal(note)
			for _, sub := range person.Subs {
				go n.push(sub, payload)
			}
			reached = true
		}
		if prefs.NtfyTopic != "" && n.Ntfy != nil {
			go n.Ntfy(prefs.NtfyTopic, note.Title, note.Body)
			reached = true
		}
		if reached {
			tried++
		}
	}
	return tried
}

func (n *Sender) push(sub store.PushSub, payload []byte) {
	// Every push service is on the Internet. With it down there is nothing
	// to try, and nothing to learn about the subscription.
	if n.Offline != nil && n.Offline() {
		return
	}
	send := n.SendPush
	if send == nil {
		send = n.defaultPush
	}
	err := send(sub, payload)
	switch {
	case err == nil:
		// The count is of consecutive failures: without this, twenty
		// scattered over a year would end a working subscription.
		if sub.Failures > 0 {
			n.Store.ClearPushFailures(sub.Endpoint)
		}
	case errors.Is(err, ErrSubscriptionGone):
		n.Store.DeletePushSub(sub.Endpoint)
	case errors.Is(err, ipguard.ErrResolution) || neterr.Transport(err):
		// The push service was never reached, so it said nothing about
		// the subscription. Counting these would delete every device's
		// subscription over one long outage, and only the device itself
		// can make a new one.
		if n.Log != nil {
			n.Log.Debug("push not delivered", "err", err)
		}
	default:
		n.Store.NotePushFailure(sub.Endpoint)
		if sub.Failures >= 20 {
			n.Store.DeletePushSub(sub.Endpoint)
		}
		if n.Log != nil {
			n.Log.Debug("push", "err", err)
		}
	}
}
