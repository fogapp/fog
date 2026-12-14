package dockerx

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

// A refused GET carries the daemon's own words and status, not just a code.
func TestGetErrorCarriesTheDaemonMessage(t *testing.T) {
	c := engineClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		io.WriteString(w, `{"message":"layer store is corrupt"}`)
	}))
	_, err := c.Inspect(context.Background(), "abc")
	var ae *APIError
	if !errors.As(err, &ae) {
		t.Fatalf("err = %v, want an *APIError", err)
	}
	if ae.Status != 500 || ae.Message != "layer store is corrupt" || ae.Op != "GET /containers/abc/json" {
		t.Errorf("APIError = %+v", ae)
	}
	if err.Error() != "docker API GET /containers/abc/json: HTTP 500: layer store is corrupt" {
		t.Errorf("err = %q", err)
	}
}

func TestLogsErrorCarriesTheDaemonMessage(t *testing.T) {
	c := engineClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		io.WriteString(w, `{"message":"No such container: abc"}`)
	}))
	_, err := c.Logs(context.Background(), "abc", false, "10", false)
	if !hasStatus(err, http.StatusNotFound) || !strings.Contains(err.Error(), "No such container: abc") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "?") {
		t.Errorf("the query string leaked into the error: %v", err)
	}
}

// LogsSince asks for stamped lines after the cursor and hands back the
// demultiplexed text.
func TestLogsSinceAsksForStampedLinesAfterTheCursor(t *testing.T) {
	var query string
	c := engineClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.RawQuery
		payload := "2026-11-28T03:36:16.5Z {\"msg\":\"Request\"}\n"
		frame := []byte{1, 0, 0, 0, 0, 0, 0, byte(len(payload))}
		w.Write(append(frame, payload...))
	}))
	rc, err := c.LogsSince(context.Background(), "abc", "1795842976.000000001")
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	b, _ := io.ReadAll(rc)
	if string(b) != "2026-11-28T03:36:16.5Z {\"msg\":\"Request\"}\n" {
		t.Errorf("body = %q", b)
	}
	for _, want := range []string{"since=1795842976.000000001", "timestamps=1", "stdout=1", "stderr=1"} {
		if !strings.Contains(query, want) {
			t.Errorf("query %q lacks %q", query, want)
		}
	}
	if strings.Contains(query, "follow") || strings.Contains(query, "tail") {
		t.Errorf("query %q should neither follow nor tail", query)
	}
}

// LogsTailSince asks for the same lines among the newest tail only, which
// Docker reads from the end of the log instead of from its start.
func TestLogsTailSinceAsksForTheTailAfterTheCursor(t *testing.T) {
	var query string
	c := engineClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.RawQuery
	}))
	rc, err := c.LogsTailSince(context.Background(), "abc", "1795842976.000000001", 2000)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	_, _ = io.ReadAll(rc)
	for _, want := range []string{"since=1795842976.000000001", "tail=2000", "timestamps=1", "stdout=1", "stderr=1"} {
		if !strings.Contains(query, want) {
			t.Errorf("query %q lacks %q", query, want)
		}
	}
	if strings.Contains(query, "follow") {
		t.Errorf("query %q should not follow", query)
	}
}

// networkEngine answers the network lookup with lookup, the create with
// create, and counts the creates.
type networkEngine struct {
	lookup, create int
	created        int
}

func (f *networkEngine) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/"+apiVersion)
	switch {
	case r.Method == http.MethodGet && path == "/networks/fog":
		w.WriteHeader(f.lookup)
		if f.lookup == http.StatusOK {
			io.WriteString(w, `{"Name":"fog"}`)
		} else {
			io.WriteString(w, `{"message":"lookup says no"}`)
		}
	case r.Method == http.MethodPost && path == "/networks/create":
		f.created++
		w.WriteHeader(f.create)
		io.WriteString(w, `{"message":"create says no"}`)
	default:
		w.WriteHeader(http.StatusTeapot)
	}
}

func TestEnsureNetwork(t *testing.T) {
	cases := []struct {
		name           string
		lookup, create int
		wantErr        string
		wantCreated    int
	}{
		{"exists", http.StatusOK, 0, "", 0},
		{"missing is created", http.StatusNotFound, http.StatusCreated, "", 1},
		{"created by a racer", http.StatusNotFound, http.StatusConflict, "", 1},
		{"create refused", http.StatusNotFound, http.StatusInternalServerError, "create says no", 1},
		// A daemon that can't answer says nothing about the network: before,
		// any lookup error was read as "missing" and a create was attempted.
		{"lookup fails", http.StatusInternalServerError, http.StatusCreated, "lookup says no", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &networkEngine{lookup: tc.lookup, create: tc.create}
			c := engineClient(t, f)
			err := c.EnsureNetwork(context.Background(), "fog")
			switch {
			case tc.wantErr == "" && err != nil:
				t.Errorf("err = %v", err)
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Errorf("err = %v, want it to say %q", err, tc.wantErr)
			}
			if f.created != tc.wantCreated {
				t.Errorf("creates = %d, want %d", f.created, tc.wantCreated)
			}
		})
	}
}

// lanEngine answers the LAN network's lookup with existing (or 404 when
// empty), and records what a create was asked for.
type lanEngine struct {
	existing string
	created  map[string]any
}

func (f *lanEngine) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/"+apiVersion)
	switch {
	case r.Method == http.MethodGet && path == "/networks/fog-lan":
		if f.existing == "" {
			w.WriteHeader(http.StatusNotFound)
			io.WriteString(w, `{"message":"no such network"}`)
			return
		}
		io.WriteString(w, f.existing)
	case r.Method == http.MethodPost && path == "/networks/create":
		json.NewDecoder(r.Body).Decode(&f.created)
		w.WriteHeader(http.StatusCreated)
		io.WriteString(w, `{"Id":"x"}`)
	default:
		w.WriteHeader(http.StatusTeapot)
	}
}

func TestEnsureLanNetwork(t *testing.T) {
	lan := LanNetwork{Parent: "ens18", Subnet: "192.168.1.0/24", Gateway: "192.168.1.1"}
	t.Run("missing is created as a macvlan on the host's interface", func(t *testing.T) {
		f := &lanEngine{}
		if err := engineClient(t, f).EnsureLanNetwork(context.Background(), "fog-lan", lan, map[string]string{"fog.net": "lan"}); err != nil {
			t.Fatal(err)
		}
		if f.created["Driver"] != "macvlan" || f.created["Options"].(map[string]any)["parent"] != "ens18" {
			t.Errorf("created = %v", f.created)
		}
		cfg := f.created["IPAM"].(map[string]any)["Config"].([]any)[0].(map[string]any)
		if cfg["Subnet"] != "192.168.1.0/24" || cfg["Gateway"] != "192.168.1.1" {
			t.Errorf("ipam = %v", cfg)
		}
	})
	t.Run("the same LAN is kept", func(t *testing.T) {
		f := &lanEngine{existing: `{"Driver":"macvlan","Options":{"parent":"ens18"},"IPAM":{"Config":[{"Subnet":"192.168.1.0/24"}]}}`}
		if err := engineClient(t, f).EnsureLanNetwork(context.Background(), "fog-lan", lan, nil); err != nil || f.created != nil {
			t.Errorf("err = %v, created = %v", err, f.created)
		}
	})
	t.Run("another LAN is refused", func(t *testing.T) {
		f := &lanEngine{existing: `{"Driver":"macvlan","Options":{"parent":"ens18"},"IPAM":{"Config":[{"Subnet":"10.0.0.0/24"}]}}`}
		err := engineClient(t, f).EnsureLanNetwork(context.Background(), "fog-lan", lan, nil)
		if err == nil || !strings.Contains(err.Error(), "another LAN") || f.created != nil {
			t.Errorf("err = %v, created = %v", err, f.created)
		}
	})
}
