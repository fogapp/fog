package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestPprofListenAddr(t *testing.T) {
	for _, c := range []struct {
		in, want string
		bad      bool
	}{
		{in: "", want: ""},
		{in: "0", want: ""},
		{in: "1", want: pprofAddr},
		{in: "127.0.0.1:7070", want: "127.0.0.1:7070"},
		{in: "[::1]:7070", want: "[::1]:7070"},
		{in: "localhost:7070", want: "localhost:7070"},
		{in: ":6060", bad: true},
		{in: "0.0.0.0:6060", bad: true},
		{in: "192.168.1.5:6060", bad: true},
		{in: "example.com:6060", bad: true},
		{in: "yes", bad: true},
	} {
		got, err := pprofListenAddr(c.in)
		if c.bad {
			if err == nil {
				t.Errorf("%q: got %q, want an error", c.in, got)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("%q: got %q, %v; want %q", c.in, got, err, c.want)
		}
	}
}

func TestPprofMuxServesIndex(t *testing.T) {
	rec := httptest.NewRecorder()
	pprofMux().ServeHTTP(rec, httptest.NewRequest("GET", "/debug/pprof/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("pprof index: %d", rec.Code)
	}
}
