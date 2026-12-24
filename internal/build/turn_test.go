package build

import (
	"context"
	"errors"
	"testing"
	"time"
)

// Builds past the limit wait, and say so; one that ends lets the next start,
// and one called off while it waits takes no turn.
func TestTurn(t *testing.T) {
	var done []func()
	for range maxBuilds {
		d, err := Turn(t.Context(), func() { t.Error("waited with a turn free") })
		if err != nil {
			t.Fatal(err)
		}
		done = append(done, d)
	}

	ctx, cancel := context.WithCancel(t.Context())
	if _, err := Turn(ctx, cancel); !errors.Is(err, context.Canceled) {
		t.Fatalf("called off while waiting: %v", err)
	}

	waiting, started := make(chan struct{}), make(chan func())
	go func() {
		d, _ := Turn(context.Background(), func() { close(waiting) })
		started <- d
	}()
	<-waiting
	select {
	case <-started:
		t.Fatal("started past the limit")
	case <-time.After(20 * time.Millisecond):
	}
	done[0]()
	(<-started)()
	for _, d := range done[1:] {
		d()
	}
	if len(turns) != 0 {
		t.Errorf("%d turns never given back", len(turns))
	}
}
