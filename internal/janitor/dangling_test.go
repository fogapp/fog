package janitor

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
)

// Dangling images go one at a time: a prune would end a pull in progress. One
// that can't be removed doesn't keep the rest.
func TestRemoveDanglingNeverPrunes(t *testing.T) {
	var ran []string
	j := &Janitor{Log: slog.New(slog.DiscardHandler)}
	j.runDocker = func(_ context.Context, args ...string) (string, error) {
		cmd := strings.Join(args, " ")
		ran = append(ran, cmd)
		switch {
		case strings.HasPrefix(cmd, "image ls"):
			return "sha256:a\nsha256:b\nsha256:c\n", nil
		case cmd == "image rm sha256:b":
			return "", errors.New("image is being used by a container")
		}
		return "", nil
	}
	j.removeDangling(context.Background())
	if len(ran) != 4 || !slices.Equal(ran[1:], []string{"image rm sha256:a", "image rm sha256:b", "image rm sha256:c"}) {
		t.Errorf("ran %q", ran)
	}

	ran = nil
	j.runDocker = func(_ context.Context, args ...string) (string, error) {
		ran = append(ran, strings.Join(args, " "))
		return "", nil
	}
	j.removeDangling(context.Background())
	if len(ran) != 1 {
		t.Errorf("with none to remove, ran %q", ran)
	}
}
