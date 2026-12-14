package server

import (
	"encoding/json"
	"net/http"
	"testing"
)

// A person's sidebar is theirs: nothing arranged reads as empty lists (the
// page lays out the defaults), an arrangement comes back as saved, it sits
// beside their other preferences without touching them, and a shape fog
// can't lay out is refused.
func TestSidebarPrefsAreSavedPerPerson(t *testing.T) {
	t.Parallel()

	_, h := newTestServer(t)
	c := setup(t, h)
	read := func() sidebarPrefs {
		t.Helper()
		w := do(t, h, "GET", "/api/people/me/sidebar", "", withCookie(c))
		if w.Code != http.StatusOK {
			t.Fatalf("read: %d %s", w.Code, w.Body)
		}
		var p sidebarPrefs
		if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if p := read(); p.Order == nil || p.Placed == nil || len(p.Order)+len(p.Hidden)+len(p.Shown)+len(p.Folders)+len(p.Placed)+len(p.AppOrder) != 0 {
		t.Fatalf("before any choice: %+v", p)
	}

	if w := do(t, h, "PUT", "/api/people/me/notifications", `{"ntfyTopic":"kim-phone"}`, withCookie(c)); w.Code != http.StatusOK {
		t.Fatalf("notifications: %d %s", w.Code, w.Body)
	}
	body := `{"order":["apps","folder:Media","inbox"],"hidden":["docs","app:gitea"],"shown":["sabnzbd"],
		"folders":["Media"],"placed":{"jellyfin":"Media","glass":""},"appOrder":["hub","clerk"]}`
	if w := do(t, h, "PUT", "/api/people/me/sidebar", body, withCookie(c)); w.Code != http.StatusOK {
		t.Fatalf("save: %d %s", w.Code, w.Body)
	}
	p := read()
	if len(p.Order) != 3 || p.Order[1] != "folder:Media" || len(p.Hidden) != 2 || p.Shown[0] != "sabnzbd" ||
		p.Folders[0] != "Media" || p.Placed["jellyfin"] != "Media" || p.AppOrder[1] != "clerk" {
		t.Errorf("after saving: %+v", p)
	}
	if v, placed := p.Placed["glass"]; !placed || v != "" {
		t.Errorf("glass: an app moved to the Apps list must stay placed there, got %q %v", v, placed)
	}
	w := do(t, h, "GET", "/api/people/me/notifications", "", withCookie(c))
	var n struct{ NtfyTopic string }
	json.Unmarshal(w.Body.Bytes(), &n)
	if n.NtfyTopic != "kim-phone" {
		t.Errorf("ntfy topic = %q: saving the sidebar disturbed another preference", n.NtfyTopic)
	}

	for _, bad := range []string{
		`{"folders":["a/b"]}`, `{"folders":["Media","media"]}`, `{"folders":[""]}`,
		`{"placed":{"Not An App":"Media"}}`, `{"placed":{"hub":" padded"}}`, `{"order":[" "]}`,
	} {
		if w := do(t, h, "PUT", "/api/people/me/sidebar", bad, withCookie(c)); w.Code != http.StatusBadRequest {
			t.Errorf("%s: got %d, want 400", bad, w.Code)
		}
	}
	if w := do(t, h, "GET", "/api/people/me/sidebar", ""); w.Code != http.StatusUnauthorized {
		t.Errorf("signed out: got %d, want 401", w.Code)
	}
}

// Someone who hid a folder on v0.15.23's App list page keeps it hidden.
func TestSidebarPrefsCarryAHiddenFolderOver(t *testing.T) {
	t.Parallel()
	p := parseSidebarPrefs(`{"appList":{"folders":{"Infrastructure":"hidden","Media":"merged"},"showDependencies":true}}`)
	if len(p.Hidden) != 1 || p.Hidden[0] != "folder:Infrastructure" {
		t.Errorf("hidden = %v, want the one folder hidden then", p.Hidden)
	}
	p = parseSidebarPrefs(`{"appList":{"folders":{"Infrastructure":"hidden"}},"sidebar":{"hidden":[]}}`)
	if len(p.Hidden) != 0 {
		t.Errorf("hidden = %v: an arrangement made since must win", p.Hidden)
	}
}
