package issues

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/backup"
	"gitea.lan/matthew/fog/internal/store"
)

// Checks run concurrently over one snapshot, and two of them read app
// descriptors. The cache they share must survive that — an unguarded map
// write here crashed fogd outright ("concurrent map writes") — and still
// ask each app only once a sweep.
func TestDescriptorConcurrentChecks(t *testing.T) {
	var fetches atomic.Int32
	sc := &Scanner{
		FetchDescriptor: func(context.Context, *store.App, *apps.AppSpec) (*backup.Descriptor, error) {
			fetches.Add(1)
			return &backup.Descriptor{}, nil
		},
	}
	sn := &snapshot{}
	infos := make([]appInfo, 20)
	for i := range infos {
		infos[i].app.ID = int64(i + 1)
	}

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range infos {
				if _, err := sc.descriptor(context.Background(), sn, &infos[i]); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()

	if got := fetches.Load(); got != int32(len(infos)) {
		t.Fatalf("fetched %d descriptors for %d apps; want one fetch each", got, len(infos))
	}
}
