package fsx

import (
	"testing"
	"time"
)

func TestParseStamp(t *testing.T) {
	want := time.Date(2026, 8, 27, 1, 3, 14, 0, time.UTC)
	for s, ok := range map[string]bool{
		"20260827-010314":    true,
		"20260827-010314-2":  true,
		"20260827-010314-17": true,
		"20260827-010314-":   false,
		"20260827-010314--2": false,
		"20260827-010314-2x": false,
		"20260827-010314.x":  false,
		"2026082-010314":     false,
	} {
		got, gotOK := ParseStamp(s)
		if gotOK != ok || (ok && !got.Equal(want)) {
			t.Errorf("ParseStamp(%q) = %v, %v", s, got, gotOK)
		}
	}
	if Stamp(want.In(time.FixedZone("x", 3600))) != "20260827-010314" {
		t.Error("Stamp is not UTC")
	}
}

// Same-second snapshots must each get a name of their own: the second is
// never handed the first one's.
func TestFreeStampSkipsTakenNames(t *testing.T) {
	at := time.Date(2026, 8, 27, 1, 3, 14, 0, time.UTC)
	taken := map[string]bool{"20260827-010314": true, "20260827-010314-2": true}
	if got := FreeStamp(at, func(s string) bool { return taken[s] }); got != "20260827-010314-3" {
		t.Fatalf("FreeStamp = %q", got)
	}
}
