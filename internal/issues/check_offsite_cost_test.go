package issues

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gitea.lan/matthew/fog/internal/offsite"
	"gitea.lan/matthew/fog/internal/store"
	"gitea.lan/matthew/fog/internal/store/storetest"
)

func offsiteFixture(t *testing.T) (*Scanner, *store.Store, *snapshot) {
	t.Helper()
	st, err := storetest.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	_, err = st.CreateOffsiteTarget(store.OffsiteTarget{Name: "backblaze", Provider: "b2", Bucket: "impeca", Role: "active", PricePerTB: 6.95})
	if err != nil {
		t.Fatal(err)
	}
	targets, _ := st.ListOffsiteTargets()
	return &Scanner{Store: st}, st, &snapshot{offsiteTargets: targets, now: time.Now()}
}

func addCopies(t *testing.T, st *store.Store, target int64, state string, n int, each int64) {
	t.Helper()
	for i := 0; i < n; i++ {
		c := store.OffsiteCopy{TargetID: target, Kind: store.OffsiteKindBlob, Subject: state + string(rune('a'+i)),
			Key: "k" + state + string(rune('a'+i)), Bytes: each, State: state}
		if err := st.UpsertOffsiteCopy(c); err != nil {
			t.Fatal(err)
		}
	}
}

// Far more hidden than stored, with this week's top churners named; a
// target hiding no more than it stores is quiet.
func TestOffsiteHiddenHigh(t *testing.T) {
	sc, st, sn := offsiteFixture(t)
	tid := sn.offsiteTargets[0].ID
	addCopies(t, st, tid, store.OffsiteStored, 2, 90<<30)
	addCopies(t, st, tid, store.OffsiteHidden, 4, 400<<30)
	snapID, err := st.CreateStoreFileSnapshot("/b/files/x", "s1", "", 10, 100, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	st.SetFileSnapshotChurn(snapID, map[string]int64{"Apps/Stream/cache": 600 << 30, "Content/Movies": 5 << 30})

	got := sc.checkOffsiteHiddenHigh(context.Background(), sn).findings
	if len(got) != 1 {
		t.Fatalf("findings = %+v", got)
	}
	f := got[0]
	if !strings.Contains(f.Title, "1.6 TB") || !strings.Contains(f.Detail, "Apps/Stream/cache (600 GB)") || !strings.Contains(f.Detail, "$") {
		t.Errorf("finding = %+v", f)
	}

	// Mostly stored: nothing to say.
	sc2, st2, sn2 := offsiteFixture(t)
	addCopies(t, st2, sn2.offsiteTargets[0].ID, store.OffsiteStored, 2, 500<<30)
	addCopies(t, st2, sn2.offsiteTargets[0].ID, store.OffsiteHidden, 1, 200<<30)
	if got := sc2.checkOffsiteHiddenHigh(context.Background(), sn2).findings; len(got) != 0 {
		t.Errorf("quiet target reported: %+v", got)
	}
}

// A bucket read back with no lifecycle rule is reported; one with a rule,
// or one never read, is not.
func TestOffsiteLifecycle(t *testing.T) {
	sc, st, sn := offsiteFixture(t)
	if got := sc.checkOffsiteLifecycle(context.Background(), sn).findings; len(got) != 0 {
		t.Fatalf("unread rule reported: %+v", got)
	}
	st.SetSetting(offsite.LifecycleSetting("backblaze"), "14")
	if got := sc.checkOffsiteLifecycle(context.Background(), sn).findings; len(got) != 0 {
		t.Fatalf("14-day rule reported: %+v", got)
	}
	st.SetSetting(offsite.LifecycleSetting("backblaze"), "0")
	got := sc.checkOffsiteLifecycle(context.Background(), sn).findings
	if len(got) != 1 || !strings.Contains(got[0].Fix, "Lifecycle Settings") || !strings.Contains(got[0].Fix, "impeca") {
		t.Fatalf("findings = %+v", got)
	}
}
