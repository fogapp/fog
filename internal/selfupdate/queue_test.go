package selfupdate

import (
	"context"
	"errors"
	"net/http"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

// queueFixture is applyFixture with a check already run, so the cache
// knows a newer release exists — what Queue requires.
func queueFixture(t *testing.T, artifact http.HandlerFunc) (*Updater, string) {
	t.Helper()
	u, exe := applyFixture(t, "old binary", "new binary", artifact)
	if res := u.Check(context.Background()); !res.UpdateAvailable {
		t.Fatalf("fixture check found no update: %+v", res)
	}
	u.queueTick = 10 * time.Millisecond
	return u, exe
}

// An update queued behind a busy app holds automatic work while it waits,
// installs once the app is done, and clears itself on the way out.
func TestQueuedUpdateWaitsForAppsThenInstalls(t *testing.T) {
	t.Parallel()
	u, exe := queueFixture(t, nil)
	var busy atomic.Bool
	busy.Store(true)
	u.Busy = func() []string {
		if busy.Load() {
			return []string{"sonarr"}
		}
		return nil
	}

	var be *BusyError
	if err := u.Apply(context.Background(), func(int) { t.Error("exit while busy") }); !errors.As(err, &be) {
		t.Fatalf("Apply while busy = %v, want a BusyError", err)
	}
	q, err := u.Queue("tester")
	if err != nil {
		t.Fatal(err)
	}
	if q.Version != "v9.9.9" || len(q.WaitingOn) != 1 || q.WaitingOn[0] != "sonarr" {
		t.Errorf("queued = %+v, want v9.9.9 waiting on sonarr", q)
	}
	if !u.Holding() {
		t.Fatal("Holding = false with an update queued")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	exited := make(chan int, 1)
	done := make(chan struct{})
	go func() { u.QueueLoop(ctx, func(c int) { exited <- c }, nil); close(done) }()

	time.Sleep(100 * time.Millisecond)
	if got, _ := os.ReadFile(exe); string(got) != "old binary" {
		t.Fatalf("installed while an app was busy")
	}
	busy.Store(false)
	select {
	case <-exited:
	case <-time.After(5 * time.Second):
		t.Fatal("queued update never installed after the app went idle")
	}
	<-done
	if got, _ := os.ReadFile(exe); string(got) != "new binary" {
		t.Errorf("executable = %q, want the new binary", got)
	}
	if u.Holding() {
		t.Error("still holding after the update installed")
	}
}

// Unqueue releases the hold, and the loop then installs nothing.
func TestUnqueueReleasesHold(t *testing.T) {
	t.Parallel()
	u, _ := queueFixture(t, nil)
	u.Busy = func() []string { return []string{"radarr"} }
	if _, err := u.Queue("tester"); err != nil {
		t.Fatal(err)
	}
	if err := u.Unqueue("tester"); err != nil {
		t.Fatal(err)
	}
	if u.Holding() || u.Queued() != nil {
		t.Error("still queued after Unqueue")
	}
}

// Nothing newer: nothing to queue.
func TestQueueRefusesWithoutAnUpdate(t *testing.T) {
	t.Parallel()
	u, _ := applyFixture(t, "old binary", "new binary", nil)
	u.version = "v9.9.9"
	u.Check(context.Background())
	if _, err := u.Queue("tester"); err == nil {
		t.Fatal("queued with nothing newer available")
	}
	if u.Holding() {
		t.Error("holding with nothing queued")
	}
}

// A queue whose install keeps failing is given up and reported, so the
// hold on automatic work can't last forever.
func TestQueuedUpdateGivesUpAfterRepeatedFailures(t *testing.T) {
	t.Parallel()
	u, _ := queueFixture(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "gone", http.StatusNotFound)
	})
	if _, err := u.Queue("tester"); err != nil {
		t.Fatal(err)
	}
	var now atomic.Int64
	now.Store(time.Now().UnixNano())
	u.clock = func() time.Time { return time.Unix(0, now.Add(int64(2*time.Minute))) }

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sent := make(chan string, 1)
	go u.QueueLoop(ctx, func(int) { t.Error("exited on a failed download") }, func(title, _ string, _ bool) { sent <- title })
	select {
	case <-sent:
	case <-time.After(5 * time.Second):
		t.Fatal("repeated failures were never reported")
	}
	if u.Holding() {
		t.Error("still holding after giving up")
	}
}

// A queue left over from before this fogd was installed is done.
func TestQueueClearedOnceRunningTheRelease(t *testing.T) {
	t.Parallel()
	u, _ := queueFixture(t, nil)
	u.Busy = func() []string { return []string{"x"} }
	if _, err := u.Queue("tester"); err != nil {
		t.Fatal(err)
	}
	u.version = "v9.9.9" // "restarted" on the queued release
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	u.QueueLoop(ctx, func(int) { t.Error("exit") }, nil)
	if u.Holding() {
		t.Error("stale queue survived a boot on its own release")
	}
}

// With automatic updates on, the routine check queues the release it finds
// — behind a busy app, like any queued update — and installs it once the
// app is done. Off, the same check only tells the operator.
func TestAutomaticUpdateQueuesWhatTheCheckFinds(t *testing.T) {
	t.Parallel()
	u, exe := queueFixture(t, nil)
	var busy atomic.Bool
	busy.Store(true)
	u.Busy = func() []string {
		if busy.Load() {
			return []string{"sonarr"}
		}
		return nil
	}
	if u.autoQueue(u.Cached()) || u.Holding() {
		t.Fatal("an update was queued with automatic updates off")
	}
	u.Store.SetSetting(SettingAutoUpdate, "on")
	if !u.autoQueue(u.Cached()) {
		t.Fatal("no update queued with automatic updates on")
	}
	if q := u.Queued(); q == nil || q.By != AutoActor {
		t.Fatalf("queued = %+v, want one by %s", q, AutoActor)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	exited := make(chan int, 1)
	go u.QueueLoop(ctx, func(c int) { exited <- c }, nil)
	time.Sleep(100 * time.Millisecond)
	if got, _ := os.ReadFile(exe); string(got) != "old binary" {
		t.Fatal("installed while an app was busy")
	}
	busy.Store(false)
	select {
	case <-exited:
	case <-time.After(5 * time.Second):
		t.Fatal("the automatic update never installed after the app went idle")
	}
	if got, _ := os.ReadFile(exe); string(got) != "new binary" {
		t.Errorf("executable = %q, want the new binary", got)
	}
}

// What an automatic update leaves alone: a release the operator (or the
// rollback guard) marked ignored, one it gave up on within the day, and
// one still waiting when the setting is turned off.
func TestAutomaticUpdateLeavesAlone(t *testing.T) {
	t.Parallel()
	u, exe := queueFixture(t, nil)
	u.Busy = func() []string { return []string{"sonarr"} }
	u.Store.SetSetting(SettingAutoUpdate, "on")
	res := u.Cached()

	u.Store.SetSetting("ignored_update_version", res.LatestVersion)
	if u.autoQueue(res) {
		t.Error("an ignored release was queued")
	}
	u.Store.SetSetting("ignored_update_version", "")

	u.autoStandDown(res.LatestVersion)
	if u.autoQueue(res) {
		t.Error("a release given up on a moment ago was queued again")
	}
	u.clock = func() time.Time { return time.Now().Add(autoRetryAfter + time.Minute) }
	if !u.autoQueue(res) {
		t.Fatal("a release given up on a day ago was not tried again")
	}

	u.Store.SetSetting(SettingAutoUpdate, "off")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go u.QueueLoop(ctx, func(int) { t.Error("installed with automatic updates off") }, nil)
	deadline := time.Now().Add(5 * time.Second)
	for u.Holding() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if u.Holding() {
		t.Error("the update stayed queued after automatic updates were turned off")
	}
	if got, _ := os.ReadFile(exe); string(got) != "old binary" {
		t.Errorf("executable = %q, want the old binary", got)
	}
}
