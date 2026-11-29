package main

import (
	"strings"
	"testing"
	"time"

	"gitea.lan/matthew/fog/internal/store"
)

func TestOutageSummary(t *testing.T) {
	now := time.Date(2026, 11, 12, 16, 40, 0, 0, time.Local)
	outage := store.Outage{StartedAt: time.Date(2026, 11, 12, 14, 2, 0, 0, time.Local).UTC().Format(time.RFC3339)}
	for held, want := range map[int]string{
		0: "Nothing needed your attention meanwhile.",
		1: "1 alert was raised meanwhile and follows.",
		3: "3 alerts were raised meanwhile and follow, oldest first.",
	} {
		title, body := outageSummary(outage, held, now)
		if title != "The Internet is back" || !strings.HasPrefix(body, "It was unreachable from 14:02 to 16:40. ") || !strings.Contains(body, want) {
			t.Errorf("held=%d: %q / %q", held, title, body)
		}
	}
}
