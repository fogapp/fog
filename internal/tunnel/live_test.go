package tunnel

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestJudge(t *testing.T) {
	const sock = "unix:/var/lib/fog/caddy/tunnel/caddy.sock"
	for service, want := range map[string]string{
		sock:                        "proxy",
		"https://localhost:443":     "port443",
		"https://localhost":         "port443",
		"http://127.0.0.1:80":       "port443",
		"http://localhost:20012":    "elsewhere",
		"https://192.168.1.9:8443":  "elsewhere",
		"unix:/somewhere/else.sock": "elsewhere",
		"http_status:404":           "elsewhere",
		"ssh://localhost:22":        "elsewhere",
	} {
		if got := Judge(service, sock); got != want {
			t.Errorf("Judge(%q) = %q, want %q", service, got, want)
		}
	}
}

// The connector's own endpoints, in the shapes cloudflared answers with:
// /ready's count (503 while it has none) and /config's ingress rules, whose
// last one is the hostname-less catch-all.
func TestReadLive(t *testing.T) {
	const sock = "unix:/data/caddy/tunnel/caddy.sock"
	mux := http.NewServeMux()
	mux.HandleFunc("/ready", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"status":200,"readyConnections":4,"connectorId":"x"}`))
	})
	mux.HandleFunc("/config", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"version":3,"config":{"ingress":[
			{"hostname":"fog.example.com","path":null,"service":"` + sock + `","originRequest":{}},
			{"hostname":"photos.example.com","path":null,"service":"https://localhost:443","originRequest":{}},
			{"hostname":"","path":null,"service":"http_status:404","originRequest":{}}
		],"warp-routing":{"enabled":false}}}`))
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()

	live, ok := readLive(context.Background(), ts.URL, sock)
	if !ok || live.Connections != 4 || !live.ConfigKnown || len(live.Hostnames) != 2 {
		t.Fatalf("live = %+v ok=%v", live, ok)
	}
	if live.Hostnames[0].Points != "proxy" || live.Hostnames[1].Points != "port443" {
		t.Fatalf("hostnames = %+v", live.Hostnames)
	}

	// No connector answering: nothing is claimed.
	ts.Close()
	if _, ok := readLive(context.Background(), ts.URL, sock); ok {
		t.Fatal("a dead listener read as live")
	}
}
