package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/pprof"
	"os"
	"time"
)

// pprofAddr is where FOG_PPROF=1 serves Go's profiler.
const pprofAddr = "127.0.0.1:6060"

// pprofListenAddr reads FOG_PPROF: unset, empty or "0" leaves the profiler
// off; "1" serves it on pprofAddr; anything else is an address to serve it
// on, which must be a loopback one. The profiler is never on fogd's own
// port: its goroutine dumps carry request paths and arguments, and fogd's
// port faces the network. Loopback-only, a profile needs a shell on the
// host (`curl localhost:6060/debug/pprof/heap`, or `go tool pprof` over an
// ssh tunnel).
//
// It is off by default even on loopback: tailscaled and cloudflared run
// beside fogd and forward to local ports, and host-network containers
// share this loopback, so "only this machine" is wider than it sounds.
func pprofListenAddr(v string) (string, error) {
	switch v {
	case "", "0":
		return "", nil
	case "1":
		return pprofAddr, nil
	}
	host, _, err := net.SplitHostPort(v)
	if err != nil {
		return "", fmt.Errorf("FOG_PPROF=%q: %w", v, err)
	}
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return "", fmt.Errorf("FOG_PPROF=%q: the profiler only listens on loopback (127.0.0.1, ::1 or localhost)", v)
	}
	return v, nil
}

// pprofMux is net/http/pprof's handlers on a mux of their own. Importing
// the package also registers them on http.DefaultServeMux; no fogd server
// serves that mux (the public one is the API's own handler), so this one
// is the only place they answer.
func pprofMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	return mux
}

// servePprof starts the profiler's listener when FOG_PPROF asks for one. A
// bad value or a taken port is logged and fogd carries on without it.
func (d *daemon) servePprof() {
	addr, err := pprofListenAddr(os.Getenv("FOG_PPROF"))
	if err != nil {
		d.log.Warn("pprof", "err", err)
		return
	}
	if addr == "" {
		return
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		d.log.Warn("pprof", "err", err)
		return
	}
	srv := &http.Server{Handler: pprofMux(), ReadHeaderTimeout: 10 * time.Second}
	d.log.Info("pprof listening", "addr", ln.Addr().String())
	d.spawn("pprof", func(ctx context.Context) {
		stop := context.AfterFunc(ctx, func() { srv.Close() })
		defer stop()
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			d.log.Warn("pprof", "err", err)
		}
	})
}
