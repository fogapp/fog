package release

import (
	"testing"
	"time"
)

func TestClockAhead(t *testing.T) {
	t.Parallel()

	now := time.Date(2027, 6, 1, 0, 0, 0, 0, time.UTC)
	day := 24 * time.Hour
	for _, tc := range []struct {
		name           string
		issued, served time.Time
		want           bool
	}{
		{"the source agrees with this clock: the release is old", now.Add(-200 * day), now, false},
		{"the source's clock is a year behind, and by it the release is new", now.Add(-370 * day), now.Add(-365 * day), true},
		{"behind, but the release is old by the source's clock too", now.Add(-600 * day), now.Add(-365 * day), false},
		{"an hour apart is no disagreement", now.Add(-181 * day), now.Add(-time.Hour), false},
		{"the source gave no time", now.Add(-200 * day), time.Time{}, false},
		{"an undated manifest", time.Time{}, now.Add(-365 * day), false},
	} {
		e := &StaleError{Issued: tc.issued, Served: tc.served}
		if got := e.ClockAhead(now); got != tc.want {
			t.Errorf("%s: ClockAhead = %v, want %v", tc.name, got, tc.want)
		}
	}
}
