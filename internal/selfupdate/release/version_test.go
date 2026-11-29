package release

import "testing"

func TestVersionOrder(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		cand, cur string
		want      bool
	}{
		{"v1.2.4", "v1.2.3", true},
		{"v1.10.0", "v1.9.9", true},
		{"v1.2.3", "v1.2.3", false},
		{"v1.2.2", "v1.2.3", false},
		{"v0.14.23", "v0.15.0", false},
		{"v1.2.3", "v1.2.3-rc1", true},
		{"v1.2.3-rc2", "v1.2.3-rc1", true},
		{"v1.2.3-rc1", "v1.2.3", false},
		{"v2.0.0", "dev", false}, // no place in the order: see selfupdate.TestUnversionedFogdNeedsAnExplicitOptIn
		{"garbage", "v1.0.0", false},
		{"v1.2", "v1.0.0", false},
	} {
		if got := IsNewer(tc.cand, tc.cur); got != tc.want {
			t.Errorf("IsNewer(%s, %s) = %v, want %v", tc.cand, tc.cur, got, tc.want)
		}
	}
}

// Semver 2.0.0 precedence, section 11's own example chain, plus the cases
// plain text order gets wrong (rc.9 < rc.10).
func TestPreReleasePrecedence(t *testing.T) {
	t.Parallel()

	chain := []string{
		"v1.0.0-alpha", "v1.0.0-alpha.1", "v1.0.0-alpha.beta", "v1.0.0-beta",
		"v1.0.0-beta.2", "v1.0.0-beta.11", "v1.0.0-rc.1", "v1.0.0-rc.9", "v1.0.0-rc.10", "v1.0.0",
		"v1.0.1-rc.1", "v1.0.1",
	}
	for i := range chain {
		for j := range chain {
			a, ok1 := parseVersion(chain[i])
			b, ok2 := parseVersion(chain[j])
			if !ok1 || !ok2 {
				t.Fatalf("parse %s / %s", chain[i], chain[j])
			}
			want := 0
			if i < j {
				want = -1
			} else if i > j {
				want = 1
			}
			if got := compareVersions(a, b); got != want {
				t.Errorf("compare(%s, %s) = %d, want %d", chain[i], chain[j], got, want)
			}
		}
	}
	if !IsNewer("v2.0.0-rc.10", "v2.0.0-rc.9") || IsNewer("v2.0.0-rc.9", "v2.0.0-rc.10") {
		t.Error("rc.10 must be newer than rc.9")
	}
	a, _ := parseVersion("v1.0.0+build.7")
	b, _ := parseVersion("v1.0.0")
	if compareVersions(a, b) != 0 {
		t.Error("build metadata changed precedence")
	}
	for _, bad := range []string{"v1.0.0-", "v1.0.0-rc..1", "v1.0.0-rc.$", "v1.0.0-rc_1"} {
		if _, ok := parseVersion(bad); ok {
			t.Errorf("%q parsed as a version", bad)
		}
	}
}

func TestVersionsWithLeadingZerosAreRefused(t *testing.T) {
	t.Parallel()

	for _, bad := range []string{"v01.0.0", "v1.00.0", "v1.0.00", "v1.0.0-rc.01", "v1.0.0-.", "v1.0.0-rc..1"} {
		if ValidVersion(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
	for _, good := range []string{"v0.0.0", "v10.20.30", "v1.0.0-rc.0", "v1.0.0-0a", "v1.0.0-x-y.z"} {
		if !ValidVersion(good) {
			t.Errorf("%q refused", good)
		}
	}
}
