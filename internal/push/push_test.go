package push

import (
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"gitea.lan/matthew/fog/internal/ipguard"
	"gitea.lan/matthew/fog/internal/store"
	"gitea.lan/matthew/fog/internal/store/storetest"
	"gitea.lan/matthew/fog/internal/vault"
)

// The first burst of pushes all ask for the VAPID keypair at once; they must
// agree on one pair, and it must be the one stored.
func TestVAPIDKeysMintedOnce(t *testing.T) {
	dir := t.TempDir()
	st, err := storetest.Open(filepath.Join(dir, "fog.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	v, err := vault.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	n := &Sender{Store: st, Vault: v}

	const callers = 8
	keys := make([]string, callers)
	var wg sync.WaitGroup
	for i := range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pub, err := n.VAPIDPublicKey()
			if err != nil {
				t.Error(err)
			}
			keys[i] = pub
		}()
	}
	wg.Wait()
	for _, k := range keys {
		if k == "" || k != keys[0] {
			t.Fatalf("callers disagree on the key: %q", keys)
		}
	}
	// A fresh notifier (a restart) reads back the same pair.
	again, err := (&Sender{Store: st, Vault: v}).VAPIDPublicKey()
	if err != nil || again != keys[0] {
		t.Fatalf("stored key %q, minted %q (%v)", again, keys[0], err)
	}
}

// A push subscription's endpoint is the subscriber's to choose, so fog
// never dials one on its own network: refused when subscribing, and again
// when sending, on the address actually dialed.
func TestPushNeverDialsTheLAN(t *testing.T) {
	for _, u := range []string{"https://127.0.0.1/push", "https://10.1.2.3/x", "https://[::1]/x", "https://router.lan/x", "https://nas.local/x", "http://push.example/x"} {
		if ipguard.CheckPublicURL(u, true) == nil {
			t.Errorf("%s accepted", u)
		}
	}
	if err := ipguard.CheckPublicURL("https://push.example/abc", true); err != nil {
		t.Errorf("a public endpoint refused: %v", err)
	}
	n := &Sender{}
	if err := n.defaultPush(store.PushSub{Endpoint: "https://192.168.1.1/push"}, nil); !errors.Is(err, ErrSubscriptionGone) {
		t.Errorf("sending to a LAN endpoint: %v", err)
	}
	if _, err := ipguard.PublicClient().Get("https://127.0.0.1:1/"); err == nil || !strings.Contains(err.Error(), "not one fog will fetch") {
		t.Errorf("the push client dialed loopback: %v", err)
	}
}

// A person is reached where they asked to be — and inside their quiet hours
// only by what is urgent.
func TestNotifyHonoursPrefsAndQuietHours(t *testing.T) {
	dir := t.TempDir()
	st, err := storetest.Open(filepath.Join(dir, "fog.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ann, _ := st.CreatePerson("ann", "Ann", store.PersonRoleMember)
	bob, _ := st.CreatePerson("bob", "Bob", store.PersonRoleMember)
	st.PutPushSub(ann, 0, "https://push.example/ann", "p", "a")
	st.PutPushSub(bob, 0, "https://push.example/bob", "p", "a")

	var mu sync.Mutex
	var pushed, ntfied []string
	done := make(chan struct{}, 16)
	n := &Sender{Store: st,
		SendPush: func(sub store.PushSub, payload []byte) error {
			mu.Lock()
			pushed = append(pushed, sub.Endpoint+" "+string(payload))
			mu.Unlock()
			done <- struct{}{}
			return nil
		},
		Ntfy: func(topic, title, body string) {
			mu.Lock()
			ntfied = append(ntfied, topic+": "+title)
			mu.Unlock()
			done <- struct{}{}
		},
	}
	wait := func(k int) {
		t.Helper()
		for range k {
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("a send never happened")
			}
		}
	}

	// Nobody asked for anything yet: a subscription alone is not consent.
	if n.Notify("ann", Notification{Title: "hello"}) {
		t.Fatal("notified a person who turned nothing on")
	}
	st.MergePersonPrefs(ann, `{"pushEnabled":true,"ntfyTopic":"ann-phone"}`)
	if !n.Notify("ann", Notification{Title: "hello", URL: "/x", Tag: "t", Urgent: true}) {
		t.Fatal("ann was not notified")
	}
	wait(2)
	mu.Lock()
	if len(pushed) != 1 || pushed[0] != `https://push.example/ann {"title":"hello","url":"/x","tag":"t"}` {
		t.Fatalf("pushed %q", pushed)
	}
	if len(ntfied) != 1 || ntfied[0] != "ann-phone: hello" {
		t.Fatalf("ntfied %q", ntfied)
	}
	pushed, ntfied = nil, nil
	mu.Unlock()

	// Quiet hours all day: only the urgent gets through.
	st.MergePersonPrefs(ann, `{"dnd":{"enabled":true,"start":"00:00","end":"23:59","tz":"UTC"}}`)
	if time.Now().UTC().Format("15:04") != "23:59" {
		if n.Notify("ann", Notification{Title: "later"}) {
			t.Fatal("quiet hours let a plain notice through")
		}
		if !n.Notify("ann", Notification{Title: "now", Urgent: true}) {
			t.Fatal("quiet hours held back an urgent notice")
		}
		wait(2)
	}

	// Several at once: each their own words, and only those the callback
	// names.
	st.MergePersonPrefs(bob, `{"pushEnabled":true}`)
	mu.Lock()
	pushed, ntfied = nil, nil
	mu.Unlock()
	got := n.NotifyEach([]string{"ann", "bob", "nobody"}, func(ref string) (Notification, bool) {
		return Notification{Title: "for " + ref, Urgent: true}, ref != "ann"
	})
	if got != 1 {
		t.Fatalf("NotifyEach reached %d, want bob alone", got)
	}
	wait(1)
	mu.Lock()
	defer mu.Unlock()
	if len(pushed) != 1 || pushed[0] != `https://push.example/bob {"title":"for bob"}` {
		t.Fatalf("pushed %q", pushed)
	}
}

func TestPrefsQuietWindow(t *testing.T) {
	var p Prefs
	p.DND.Enabled = true
	p.DND.Start, p.DND.End, p.DND.TZ = "22:00", "07:00", "UTC"
	at := func(h int) bool { return p.Quiet(mustTime(t, h)) }
	if !at(23) || !at(3) || at(12) || at(7) {
		t.Errorf("crossing-midnight window wrong: 23=%v 3=%v 12=%v 7=%v", at(23), at(3), at(12), at(7))
	}
	p.DND.Start, p.DND.End = "13:00", "14:00"
	if !at(13) || at(15) {
		t.Errorf("same-day window wrong")
	}
	p.DND.Enabled = false
	if at(13) {
		t.Errorf("disabled window should never be quiet")
	}
}

func mustTime(t *testing.T, hour int) time.Time {
	t.Helper()
	return time.Date(2026, 9, 4, hour, 30, 0, 0, time.UTC)
}

// An outage must not cost a device its subscription: a push that never
// reached the push service says nothing about the subscription, however
// many times it happens, and a push that arrives wipes the count clean.
func TestOutageKeepsSubscriptions(t *testing.T) {
	st, err := storetest.Open(filepath.Join(t.TempDir(), "fog.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ann, _ := st.CreatePerson("ann", "Ann", store.PersonRoleMember)
	const endpoint = "https://push.example/ann"
	st.PutPushSub(ann, 0, endpoint, "p", "a")
	sub := func() *store.PushSub {
		t.Helper()
		people, err := st.NotifyRecipients([]string{"ann"})
		if err != nil {
			t.Fatal(err)
		}
		if subs := people["ann"].Subs; len(subs) == 1 {
			return &subs[0]
		}
		return nil
	}

	var result error
	n := &Sender{Store: st, SendPush: func(store.PushSub, []byte) error { return result }}

	// Unreachable, forty times over: the lookup failing, then the dial.
	for i := range 40 {
		result = fmt.Errorf("post: %w", &net.OpError{Op: "dial", Err: syscall.ENETUNREACH})
		if i%2 == 0 {
			result = fmt.Errorf("checking the endpoint: %w", ipguard.ErrResolution)
		}
		n.push(*sub(), nil)
	}
	if s := sub(); s == nil || s.Failures != 0 {
		t.Fatalf("after an outage the subscription is %+v, want it kept with no failures counted", s)
	}

	// The push service answering with an error does count…
	result = errors.New("push endpoint answered 500")
	for range 3 {
		n.push(*sub(), nil)
	}
	if s := sub(); s == nil || s.Failures != 3 {
		t.Fatalf("after three refusals: %+v", s)
	}
	// …until one arrives.
	result = nil
	n.push(*sub(), nil)
	if s := sub(); s == nil || s.Failures != 0 {
		t.Fatalf("after a delivery: %+v", s)
	}
	// Gone is still gone.
	result = ErrSubscriptionGone
	n.push(*sub(), nil)
	if s := sub(); s != nil {
		t.Fatalf("a gone subscription was kept: %+v", s)
	}
}
