package server

import (
	"context"
	"net/http"
	"os/exec"
	"time"
)

// powerOffQuiesce bounds how long the apps get to stop before the power goes
// regardless: well inside the two minutes the UI waits before calling a
// shutdown stuck, and the host's own shutdown stops whatever is left.
const powerOffQuiesce = 60 * time.Second

// Powering the host from the UI: a home server rarely has a keyboard
// attached, and "turn it off and on again" otherwise means pulling the plug.
// After a reboot fogd comes back via systemd (Restart=always +
// WantedBy=multi-user.target), remounting NAS shares on the way up; after a
// shutdown nothing comes back until someone presses the power button.

func rebootHost() error {
	if err := exec.Command("systemctl", "reboot").Run(); err != nil {
		// Non-systemd fallback (and dev machines, where it fails harmlessly).
		return exec.Command("reboot").Run()
	}
	return nil
}

func shutdownHost() error {
	if err := exec.Command("systemctl", "poweroff").Run(); err != nil {
		return exec.Command("shutdown", "-h", "now").Run()
	}
	return nil
}

func (s *Server) handleReboot(w http.ResponseWriter, r *http.Request) {
	s.powerOff(w, r, "system.reboot", "reboot", s.rebootFn)
}

func (s *Server) handleShutdown(w http.ResponseWriter, r *http.Request) {
	s.powerOff(w, r, "system.shutdown", "shutdown", s.shutdownFn)
}

// powerOff answers first and pulls the floor out after: the UI needs the 200
// to land so it can show "rebooting" or "shutting down" instead of a dead
// connection error.
//
// Before the power goes, fogd stops the apps itself (QuiesceForPowerOff).
// The host's shutdown would stop every container at once, Postgres among
// them, and every app still running would report its lost database as an
// error. Postgres and fog's other system containers stay up until the host
// stops them, by which time nothing is using them.
func (s *Server) powerOff(w http.ResponseWriter, r *http.Request, action, what string, fn func() error) {
	s.audit(r, action, "", nil)
	s.log.Info(what+" requested", "user", s.actor(r))
	writeOK(w)
	time.AfterFunc(2*time.Second, func() {
		var resume func(context.Context)
		if s.engine != nil {
			ctx, cancel := context.WithTimeout(context.Background(), powerOffQuiesce)
			resume = s.engine.QuiesceForPowerOff(ctx)
			cancel()
		}
		if err := fn(); err != nil {
			s.log.Error(what+" failed", "err", err)
			// Still up: the apps it stopped are to run.
			if resume != nil {
				resume(context.Background())
			}
		}
	})
}
