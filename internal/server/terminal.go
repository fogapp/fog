package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os/exec"
	"time"

	"github.com/coder/websocket"
	"github.com/creack/pty"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/dockerx"
	"gitea.lan/matthew/fog/internal/pg"
)

// handleAppExec bridges a websocket to `docker exec -it` through a local pty.
// Binary messages carry terminal bytes both ways; text messages carry control
// JSON ({"type":"resize","cols":N,"rows":N}).
func (s *Server) handleAppExec(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	cmd := r.URL.Query().Get("cmd")
	if cmd == "" {
		cmd = "/bin/sh"
	}
	process := r.URL.Query().Get("process")

	// With no process named, attach to the app's main container — not a
	// sidecar, which is a different program entirely.
	c, err := s.docker.ProcessContainer(r.Context(), name, process)
	if errors.Is(err, dockerx.ErrNoContainer) || (err != nil && !errors.Is(err, dockerx.ErrNoProcess)) {
		notFound(w, "no container for app")
		return
	}
	if err != nil || c.State != "running" {
		conflict(w, "container not running")
		return
	}
	target := c.ID

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{})
	if err != nil {
		return
	}
	defer conn.Close(websocket.StatusNormalClosure, "")

	// The shell command line is passed to sh -c inside the container so
	// operators can type "bundle exec rails console" naturally.
	ex := exec.Command("docker", "exec", "-it", target, "sh", "-c", cmd)
	serveTTY(r.Context(), conn, ex, func() { s.audit(r, "app.exec", name, map[string]any{"cmd": cmd}) })
}

// handleAppPsql opens psql on one of the app's managed databases, signed in
// as the app's own role (pg.Console), over the same websocket protocol as
// handleAppExec. ?db= picks a database the app declares; empty is its
// first. Anything that keeps the session from starting is written into the
// terminal, where the operator is looking, rather than answered as an HTTP
// status the page would only show as "[session ended]".
func (s *Server) handleAppPsql(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	app, err := s.store.AppByName(name)
	if err != nil {
		notFound(w, "app not found")
		return
	}

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{})
	if err != nil {
		return
	}
	defer conn.Close(websocket.StatusNormalClosure, "")
	fail := func(msg string) {
		conn.Write(r.Context(), websocket.MessageBinary, []byte("\x1b[31m"+msg+"\x1b[0m\r\n"))
	}

	_, spec, err := apps.SpecAt(s.store, app.ID, 0)
	if err != nil {
		fail("Couldn't read the app's spec: " + err.Error())
		return
	}
	if spec.Needs == nil || spec.Needs.Postgres == nil {
		fail("This app has no database managed by fog.")
		return
	}
	if s.engine == nil || s.engine.PG == nil {
		fail("Fog's database cluster isn't available.")
		return
	}
	if s.pgUpgrader != nil && s.pgUpgrader.Status().Running {
		fail("The database cluster is being upgraded; try again when the upgrade is done.")
		return
	}
	if !containerRunning(r.Context(), pg.ContainerName) {
		fail("Fog's database cluster isn't running.")
		return
	}
	db := r.URL.Query().Get("db")
	ex, err := s.engine.PG.Console(app.Name, app.ID, spec.Needs.Postgres.Databases, db)
	if err != nil {
		fail(err.Error())
		return
	}
	if db == "" {
		db = spec.Needs.Postgres.Databases[0]
	}
	serveTTY(r.Context(), conn, ex, func() { s.audit(r, "app.psql", name, map[string]any{"db": db}) })
}

// containerRunning says whether the named container exists and is running.
func containerRunning(ctx context.Context, name string) bool {
	out, err := exec.CommandContext(ctx, "docker", "inspect", "-f", "{{.State.Running}}", name).Output()
	return err == nil && string(out) == "true\n"
}

// serveTTY runs ex on a local pty and bridges it to conn until either side
// ends or four hours pass. audit is called once the process has started.
func serveTTY(reqCtx context.Context, conn *websocket.Conn, ex *exec.Cmd, audit func()) {
	tty, err := pty.Start(ex)
	if err != nil {
		conn.Write(reqCtx, websocket.MessageBinary, []byte("failed to start: "+err.Error()+"\r\n"))
		return
	}
	defer func() {
		tty.Close()
		if ex.Process != nil {
			ex.Process.Kill()
		}
		ex.Wait()
	}()
	audit()

	ctx, cancel := context.WithTimeout(reqCtx, 4*time.Hour)
	defer cancel()

	// pty -> ws
	go func() {
		buf := make([]byte, 8192)
		for {
			n, err := tty.Read(buf)
			if n > 0 {
				if werr := conn.Write(ctx, websocket.MessageBinary, buf[:n]); werr != nil {
					cancel()
					return
				}
			}
			if err != nil {
				conn.Close(websocket.StatusNormalClosure, "process exited")
				cancel()
				return
			}
		}
	}()

	// ws -> pty (+ control messages)
	for {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		if typ == websocket.MessageText {
			var ctl struct {
				Type string `json:"type"`
				Cols uint16 `json:"cols"`
				Rows uint16 `json:"rows"`
			}
			if json.Unmarshal(data, &ctl) == nil && ctl.Type == "resize" && ctl.Cols > 0 {
				pty.Setsize(tty, &pty.Winsize{Cols: ctl.Cols, Rows: ctl.Rows})
			}
			continue
		}
		if _, err := tty.Write(data); err != nil {
			return
		}
	}
}
