package dockerx

import "testing"

func TestSplitTag(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		ref, repo, tag string
		ok             bool
	}{
		{"nginx", "nginx", "latest", true},
		{"nginx:1.27", "nginx", "1.27", true},
		{"lscr.io/linuxserver/jellyfin:latest", "lscr.io/linuxserver/jellyfin", "latest", true},
		{"registry.lan:5000/app", "registry.lan:5000/app", "latest", true},
		{"registry.lan:5000/app:v2", "registry.lan:5000/app", "v2", true},
		{"nginx@sha256:abc", "", "", false},
		{"nginx:1.27@sha256:abc", "", "", false},
		{"", "", "", false},
	} {
		repo, tag, ok := SplitTag(tc.ref)
		if repo != tc.repo || tag != tc.tag || ok != tc.ok {
			t.Errorf("SplitTag(%q) = %q, %q, %v; want %q, %q, %v", tc.ref, repo, tag, ok, tc.repo, tc.tag, tc.ok)
		}
	}
}
