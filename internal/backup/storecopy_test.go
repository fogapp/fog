package backup

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A producer that finishes at once is seen to have finished at once. A
// fixed 5s first tick made every snapshot of a small app take 5s, and an
// update waits on its snapshot.
func TestPollJobSeesAQuickJobQuickly(t *testing.T) {
	var asks atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if asks.Add(1) < 3 {
			w.Write([]byte(`{"status":"running"}`))
			return
		}
		w.Write([]byte(`{"status":"completed","artifact":{"bytes":3,"sha256":"abc"}}`))
	}))
	defer srv.Close()
	m, _ := legacyBackupManager(t)
	c := &appClient{base: srv.URL, token: "tok"}

	start := time.Now()
	art, err := m.pollJob(context.Background(), c, "demo", "j1")
	if err != nil || art.SHA256 != "abc" {
		t.Fatalf("poll: %+v %v", art, err)
	}
	// 250ms + 500ms + 1s of waits before the third ask.
	if took := time.Since(start); took > 2500*time.Millisecond {
		t.Fatalf("a job done on the third ask took %s to be seen", took)
	}
}

// A snapshot in front of an update hands back as soon as its directory is
// written: the store copy runs behind it, outlives the update's context,
// and lands on the row.
func TestPreUpdateStoreCopyRunsBehind(t *testing.T) {
	fakeDocker(t, "0")
	m, st := legacyBackupManager(t)
	t.Cleanup(m.CloseChunkStore)
	ctx, cancel := context.WithCancel(context.Background())

	id, err := m.BackupApp(ctx, "demo", "pre-update")
	if err != nil {
		t.Fatal(err)
	}
	cancel() // the update is over; the copy carries on
	m.WaitStored()
	b, _ := st.BackupByID(id)
	if b.StoreSnapshot == "" || b.StoreVerifiedAt == "" || b.StoreError != "" {
		t.Fatalf("row after the copy: snapshot %q verified %q error %q", b.StoreSnapshot, b.StoreVerifiedAt, b.StoreError)
	}
	if _, ok := m.pendingStore.Load(id); ok {
		t.Fatal("a finished copy is still marked pending")
	}
}

// A reader of a backup whose store copy is still running waits for it, and
// then reads the row as the copy left it. The copy's last step can retire
// the directory the reader was given.
func TestReaderWaitsForPendingStoreCopy(t *testing.T) {
	fakeDocker(t, "0")
	m, st := legacyBackupManager(t)
	t.Cleanup(m.CloseChunkStore)
	ctx := context.Background()
	id, err := m.BackupApp(ctx, "demo", "manual")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := st.BackupByID(id)

	done := make(chan struct{})
	m.pendingStore.Store(id, done)
	got := make(chan error, 1)
	go func() {
		_, release, err := m.BackupFiles(ctx, b)
		if err == nil {
			release()
		}
		got <- err
	}()
	select {
	case err := <-got:
		t.Fatalf("read went ahead while the copy was pending: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	m.pendingStore.Delete(id)
	close(done)
	if err := <-got; err != nil {
		t.Fatal(err)
	}

	// A reader that gives up waiting says so.
	again := make(chan struct{})
	m.pendingStore.Store(id, again)
	defer close(again)
	cctx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if _, _, err := m.BackupFiles(cctx, b); err == nil || !strings.Contains(err.Error(), "deadline") {
		t.Fatalf("a reader past its deadline: %v", err)
	}
}
