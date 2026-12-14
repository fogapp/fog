package apps

import (
	"slices"
	"testing"
)

// What was changed since an app was made: Paperclip's case, a start command
// its catalog entry gave it and a save took away, beside the ordinary edits
// an operator makes.
func TestChangesSince(t *testing.T) {
	then := AppSpec{
		Source:  Source{Type: "image", Image: "x:1"},
		Env:     map[string]string{"MODE": "private", "TZ": "UTC"},
		Secrets: []string{"KEY"},
		Volumes: []Volume{{Name: "data", Mount: "/data"}},
		Routes:  []Route{{Port: 3100}},
		Command: []string{"sh", "-c", "exec node x"},
	}
	now := AppSpec{
		Source:      Source{Type: "image", Image: "x:1"},
		Env:         map[string]string{"MODE": "private", "TZ": "America/Denver", "EXTRA": "1"},
		Secrets:     []string{"KEY"},
		Volumes:     []Volume{{Name: "data", Mount: "/data", Files: "apps/x"}},
		Routes:      []Route{{Port: 3100, Host: "clip"}},
		MemoryLimit: "2g",
	}
	got, err := ChangesSince(then, now)
	if err != nil {
		t.Fatal(err)
	}
	want := []SpecChange{
		{"env", "TZ", "changed"},
		{"env", "EXTRA", "added"},
		{"command", "", "removed"},
		{"memory limit", "", "added"},
	}
	for _, w := range want {
		if !slices.Contains(got, w) {
			t.Errorf("missing %+v in %+v", w, got)
		}
	}
	// Where a volume lives and what a route answers to are the operator's
	// answers at install, not edits.
	if len(got) != len(want) {
		t.Errorf("got %+v, want only %+v", got, want)
	}

	if same, err := ChangesSince(then, then); err != nil || len(same) != 0 {
		t.Errorf("unchanged: %+v, %v", same, err)
	}
}
