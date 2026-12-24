package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"gitea.lan/matthew/fog/internal/appevents"
	"gitea.lan/matthew/fog/internal/connectivity"
	"gitea.lan/matthew/fog/internal/homedns"

	"gitea.lan/matthew/fog/internal/appcall"
	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/backup"
	"gitea.lan/matthew/fog/internal/build"
	"gitea.lan/matthew/fog/internal/config"
	"gitea.lan/matthew/fog/internal/dnssync"
	"gitea.lan/matthew/fog/internal/dockerx"
	"gitea.lan/matthew/fog/internal/downstream"
	"gitea.lan/matthew/fog/internal/fed"
	"gitea.lan/matthew/fog/internal/feedback"
	"gitea.lan/matthew/fog/internal/files"
	"gitea.lan/matthew/fog/internal/filesfed"
	"gitea.lan/matthew/fog/internal/flare"
	"gitea.lan/matthew/fog/internal/issues"
	"gitea.lan/matthew/fog/internal/janitor"
	"gitea.lan/matthew/fog/internal/jobs"
	"gitea.lan/matthew/fog/internal/maintenance"
	"gitea.lan/matthew/fog/internal/metrics"
	"gitea.lan/matthew/fog/internal/nas"
	"gitea.lan/matthew/fog/internal/notify"
	"gitea.lan/matthew/fog/internal/offsite"
	"gitea.lan/matthew/fog/internal/pg"
	"gitea.lan/matthew/fog/internal/pgwatch"
	"gitea.lan/matthew/fog/internal/portfwd"
	"gitea.lan/matthew/fog/internal/proxy"
	"gitea.lan/matthew/fog/internal/selfupdate"
	"gitea.lan/matthew/fog/internal/server"
	"gitea.lan/matthew/fog/internal/signin"
	"gitea.lan/matthew/fog/internal/signing"
	"gitea.lan/matthew/fog/internal/store"
	"gitea.lan/matthew/fog/internal/tunnel"
	"gitea.lan/matthew/fog/internal/updates"
	"gitea.lan/matthew/fog/internal/vault"
	"gitea.lan/matthew/fog/internal/vpn"
	"gitea.lan/matthew/fog/internal/wan"
)

// The wire steps build fogd's components. Each reads only what an earlier
// step set; none starts a goroutine — that is the start steps' job.

// wireApps builds the app engine and what hangs directly off it: the
// proxy, backups, update checks, the janitor and the host sampler.
func (d *daemon) wireApps() {
	cfg, st, vlt, log := d.cfg, d.st, d.vlt, d.log
	d.docker = dockerx.New()
	d.events = appevents.New(st)
	d.keys = &signing.Keyring{Store: st, Vault: d.vlt}
	d.notifier = &notify.Notifier{Store: st, Log: log, Events: d.events}
	d.conn = &connectivity.Monitor{Store: st, Log: log, LocalDomain: func() string {
		domain, _ := st.GetSetting(store.SettingBaseDomain)
		return domain
	}}
	// Each change of state goes out on the event stream, so an app can
	// hold its own Internet-bound work the way fog holds its.
	d.notifier.Unreachable = d.conn.Unreachable
	// The household is told once, in the Inbox, in place of a dozen
	// symptoms; the notice comes down when the catch-up run has finished.
	d.conn.Subscribe(connectivity.Notices(st, nil))
	d.conn.CatchUp = d.catchUp
	d.conn.Subscribe(func(c connectivity.Change) {
		data := map[string]any{"key": "fog:connectivity", "state": c.To, "from": c.From}
		if c.Outage.StartedAt != "" {
			data["since"] = c.Outage.StartedAt
		}
		if c.Outage.EndedAt != "" {
			data["until"] = c.Outage.EndedAt
		}
		if err := d.events.PublishFog(connectivity.Event, string(c.To), data); err != nil {
			log.Warn("publish connectivity event", "err", err)
		}
	})
	// What lands in the Inbox goes out on the event stream too, so an app
	// that reads it (a desk display, a dashboard)
	// needs no way into fog's own pages.
	st.OnNotice(func(kind, app, title, body string) {
		if err := d.events.PublishFog(notify.InboxEvent, title, notify.InboxNotice(kind, app, title, body)); err != nil {
			log.Warn("publish inbox event", "kind", kind, "err", err)
		}
	})
	// Containers — Caddy and the apps alike — reach fogd through the docker
	// host gateway, on whatever port fogd actually listens.
	var hostAddr string
	if port := d.listenPort(); port != "" {
		hostAddr = "host.docker.internal:" + port
	}
	d.px = &proxy.Proxy{DataDir: cfg.DataDir, Store: st, Vault: vlt, Log: log, Docker: d.docker, FogUpstream: hostAddr}
	d.engine = &apps.Engine{
		Store:   st,
		Vault:   vlt,
		Docker:  d.docker,
		Mat:     newMaterializer(cfg.DataDir, cfg.Dev),
		Builder: &build.Builder{DataDir: cfg.DataDir, Downstream: &downstream.Repos{Dir: filepath.Join(cfg.DataDir, "downstream")}},
		PG:      &pg.Manager{DataDir: cfg.DataDir, Store: st, Vault: vlt, Log: log, Network: apps.NetworkName, SealedNetwork: apps.SealedNetworkName, Docker: d.docker},
		Log:     log,

		DevPermissiveProbe: cfg.Dev,
		Notify:             d.notifier.Send,
		Signin:             &signin.Registry{Store: st, Vault: vlt},
		FogHostAddr:        hostAddr,
	}
	// A bind of another app's Drive folder renders when that app shares it
	// with this one (apps.Engine.SharesFor).
	// The shared Postgres's outages: one record, and one notice, in place
	// of every app's lost-connection errors (internal/pgwatch). What fog
	// does to the cluster itself is planned.
	d.pgw = &pgwatch.Watcher{Store: st, Docker: d.docker, Log: log, Notify: d.notifier.Send,
		Publish: func(state string, data map[string]any) {
			if err := d.events.PublishFog(pgwatch.EventType, state, data); err != nil {
				log.Warn("publish postgres event", "err", err)
			}
		}}
	d.engine.PG.Expect = d.pgw.Expect
	d.engine.Mat.SharesFor = d.engine.SharesFor
	d.engine.Mat.CheckDevice = apps.CheckHostDevice
	d.engine.Unreachable = d.conn.Unreachable

	d.bk = &backup.Manager{DataDir: cfg.DataDir, Store: st, PG: d.engine.PG, Mat: d.engine.Mat, Log: log, Notify: d.notifier.Send, Engine: d.engine, Vault: vlt}
	d.engine.AnswersBackupContract = func(ctx context.Context, app *store.App, spec *apps.AppSpec) error {
		_, err := d.bk.Descriptor(ctx, app, spec)
		return err
	}
	// Seal a recovery-kit passphrase an older fog left in the settings table.
	if err := backup.MigrateKitPassphrase(st, vlt); err != nil {
		log.Warn("sealing the stored recovery-kit passphrase", "err", err)
	}
	d.engine.RemoveBackups = d.bk.RemoveAppBackups
	d.engine.RestoresStaged = d.bk.RestoresStaged
	d.engine.StageArtifact = d.bk.StageArtifact
	d.upd = &updates.Checker{Store: st, Engine: d.engine, Backup: d.bk, Log: log, Notify: d.notifier.Send,
		Unreachable: d.conn.Unreachable,
		Restack: func(ctx context.Context, app *store.App, spec *apps.AppSpec, actor string) error {
			_, err := maintenance.Restack(ctx, d.engine, app, spec, actor, true)
			return err
		}}
	d.updater = &selfupdate.Updater{Store: st, Vault: vlt, Busy: d.engine.DeployingApps, Unreachable: d.conn.Unreachable}
	d.upd.Hold = d.updater.Holding
	d.bk.Hold = d.updater.Holding
	d.jan = &janitor.Janitor{Store: st, DataDir: cfg.DataDir, BackupsRoot: d.bk.Root, Log: log, AppLock: d.engine.WithLock, StoreHas: d.bk.StoreHasSnapshot}
	d.engine.Builder.Trim = d.jan.TrimBuilder
	d.engine.Builder.Source = func() string { return selfupdate.EffectiveSource(st) }
	d.sampler = metrics.New(cfg.DataDir, 10*time.Second, time.Hour)
	d.sampler.OnSample = d.reportHost
}

// wireNetworking builds what connects this box to the outside: the tunnel,
// away access, per-app ports, NAS shares and public DNS.
func (d *daemon) wireNetworking() {
	cfg, st, vlt, log := d.cfg, d.st, d.vlt, d.log
	d.tun = &tunnel.Manager{Store: st, Vault: vlt, Log: log, BinPath: os.Getenv("FOG_CLOUDFLARED_PATH")}
	// Away access: tailscaled, supervised the same way, advertising one
	// route — this box's own LAN address — so the domain keeps resolving
	// to the same place from the road as it does at home.
	d.vpnMgr = &vpn.Manager{Store: st, Vault: vlt, Log: log, DataDir: cfg.DataDir, BinDir: os.Getenv("FOG_TAILSCALE_BIN_DIR"), LANIP: wan.LANIP}
	d.px.Tailnet = func() bool { return d.vpnMgr.Enabled() && d.vpnMgr.OwnRouteOnly() }
	d.fwd = &portfwd.Forwarder{Store: st, Docker: d.docker, Log: log}
	d.nasMgr = &nas.Manager{Store: st, Vault: vlt, DataDir: cfg.DataDir, Log: log, Offline: d.conn.Offline}
	// Before an app starts: the NAS shares behind its volumes, then Apps or
	// Content where they live on another disk — which may itself be on a
	// share, so the share's mount comes first.
	d.engine.EnsureMounts = func(ctx context.Context, paths []string) error {
		for _, folder := range []string{files.AppsDir, files.ContentDir} {
			if loc := d.fm.Location(folder); loc != "" {
				paths = append(paths, loc)
			}
		}
		if err := d.nasMgr.EnsureForPaths(ctx, paths); err != nil {
			return err
		}
		return d.fm.EnsurePlacementsFor(ctx, paths)
	}
	// Public wildcard DNS follows the address the operator chose — this
	// server's LAN address, or the house's public one. Without this, moving
	// the machine to a new network (or the ISP handing out a new address)
	// leaves *.<domain> pointing at the old place until someone re-runs the
	// domain wizard. Built here so the handlers share the one keeper whose
	// loop runs below.
	d.home = &homedns.Server{Store: st, DataDir: cfg.DataDir, Log: log, LANIP: wan.LANIP,
		Domain:  func() string { v, _ := st.GetSetting(store.SettingBaseDomain); return v },
		Offline: d.conn.Offline, Unreachable: d.conn.Unreachable}
	// This machine may look names up through the house's DNS, which is
	// fogd's own: a release check in the seconds after a restart (the page
	// asks as it loads) waits for it rather than failing.
	d.updater.WaitDNS = func(ctx context.Context) bool { return d.home.WaitServing(ctx, 15*time.Second) }
	d.dns = &dnssync.Keeper{Store: st, Vault: vlt, Log: log, Notify: d.notifier.Send, Offline: d.conn.Offline}
}

// wireFederation builds the peer service and the forwarders that ride it.
func (d *daemon) wireFederation() {
	st, vlt, log := d.st, d.vlt, d.log
	d.fedSvc = &fed.Service{Store: st, Vault: vlt, Log: log, Version: config.Version, DirectoryFor: d.engine.DirectoryFor,
		Unreachable: d.conn.Unreachable}
	// Domainless instances advertise their live LAN address in heartbeats,
	// derived fresh on every dial — so a peer paired by IP hears the new
	// address after this box moves networks, instead of holding the old one
	// forever.
	if port := d.listenPort(); port != "" {
		d.fedSvc.SelfURLFallback = func() string {
			ip := wan.LANIP()
			if ip == "" {
				return ""
			}
			return "http://" + ip + ":" + port
		}
	}
	d.flareFwd = &flare.Forwarder{Store: st, Fed: d.fedSvc, Log: log}
	d.feedbackFwd = &feedback.Forwarder{Store: st, Fed: d.fedSvc, Log: log}
}

// wireFiles builds Fog's own files root (the Drive page, its index, and its
// jobs) and Files across peers.
func (d *daemon) wireFiles() {
	st, log := d.st, d.log
	fm := files.New(d.cfg.DataDir, st, log)
	d.fm = fm
	fm.InstallTools = true
	// Drive's snapshots live in the backups' incremental store.
	fm.ChunkStore = d.bk.ChunkStore
	d.bk.RepointSnapshot = fm.RepointStoreSnapshots
	d.bk.ThinDrive = fm.ThinOldest
	// A backup failing for want of room right now — Drive's snapshot, an
	// offsite check — has the space guard collect what is already let go
	// within the hour, however full the disk reads.
	d.bk.SpaceStarved = func() bool {
		notices, err := st.ActiveNotices()
		if err != nil {
			return false
		}
		for _, n := range notices {
			if n.Kind == files.NoticeFilesBackupNoSpace || n.Kind == offsite.NoticeVerifyNoRoom {
				return true
			}
		}
		return false
	}
	// A volume that names a Files folder resolves against the live root at
	// deploy time, and the folder is made through Files so it is owned,
	// indexed, and badged like everything else there.
	d.engine.Mat.FilesRoot = fm.Root
	d.engine.Mat.BaseDomain = func() string {
		domain, _ := st.GetSetting(store.SettingBaseDomain)
		return domain
	}
	d.engine.Mat.EnsureFilesDir = fm.EnsureDir
	// A host path on a NAS share the operator set up is fog's own storage,
	// and binds with no acknowledgement (internal/apps/hostaccess.go).
	d.engine.Mat.ManagedRoots = func() []string {
		shares, _ := d.st.ListNasShares()
		out := make([]string, 0, len(shares))
		for _, sh := range shares {
			out = append(out, sh.MountPoint)
		}
		return out
	}
	// Deleting an app with its data takes its own folder in Drive too, to
	// Drive's trash rather than straight off the disk.
	d.engine.TrashDriveFolder = fm.TrashAppFolder
	fm.BackupRoot = d.bk.Root
	// Moving the backup directory waits for, and then holds off, every
	// backup, Drive snapshot, restore and verify.
	fm.HoldBackupDir = d.bk.HoldDir
	fm.LockBackupDir = d.bk.LockDir
	fm.Notify = d.notifier.Send
	// A folder an app mounts as a volume must not be moved or trashed
	// from under it.
	fm.MountedPaths = fm.AppMounts
	// Moving Apps or Content to another disk stops the apps that use the
	// folder for the length of the job.
	fm.StopAppsUnder = func(ctx context.Context, path string) ([]string, error) {
		return d.engine.StopAppsUnder(ctx, path, "files-placement")
	}
	fm.StartApps = func(ctx context.Context, names []string) error {
		return d.engine.StartApps(ctx, names, "files-placement")
	}
	// Files across peers: shares, subscriptions, nudges.
	d.ffed = filesfed.New(fm, d.fedSvc, st, log)
	d.ffed.Offline = d.conn.Offline
	d.ffed.Notify = d.notifier.Send
	// It rules on mounting a peer's copy at deploy time.
	d.engine.Mat.MountPolicy = d.ffed.MountPolicy
}

// wireOffsite builds the locker in the cloud. The recovery-kit passphrase is
// its one secret; the server name names new lockers.
func (d *daemon) wireOffsite() {
	st, bk, engine, fm := d.st, d.bk, d.engine, d.fm
	d.off = &offsite.Manager{DataDir: d.cfg.DataDir, Store: st, Vault: d.vlt, Log: d.log, Notify: d.notifier.Send,
		Unreachable:   d.conn.Unreachable,
		Passphrase:    func() string { return backup.KitPassphrase(st, d.vlt) },
		ServerName:    func() string { v, _ := st.GetSetting(store.SettingServerName); return v },
		BackupRoot:    bk.Root,
		BackupFiles:   bk.BackupFiles,
		ChunkStore:    bk.ChunkStore,
		StoreKey:      bk.StoreKeyBytes,
		PathAvailable: bk.PathAvailable,
		HoldBackupDir: bk.HoldDir,
		Jobs:          jobs.New(),
		RestoreApp:    bk.RestoreApp,
		TestRestore:   bk.TestRestore,
		Deployed: func(name string) bool {
			_, err := os.Stat(filepath.Join(engine.Mat.AppDir(name), "compose.yaml"))
			return err == nil
		},
		DeployRestored: engine.DeployRecovered,
		Deploy:         func(ctx context.Context, name string) error { return engine.Deploy(ctx, name, 0, "offsite") },
		FilesRoot:      fm.Root,
		FilesJobs:      fm.Jobs,
		FilesRestored:  func() { d.spawn("files walk after restore", func(ctx context.Context) { fm.Walk(ctx) }) }}
	// Damage the nightly scrub finds is repaired from the locker's copy.
	bk.HealChunks = d.off.HealChunks
	// An app proven offsite keeps a shorter history on the local disk.
	bk.OffsiteCover = d.off.AppCover
}

// wireIssues builds the configuration scanner: spec-vs-reality
// discrepancies filed as issues.
func (d *daemon) wireIssues() {
	st, docker := d.st, d.docker
	d.iss = &issues.Scanner{
		Store: st, Log: d.log, Notify: d.notifier.Send,
		Docker: docker, DockerAvailable: docker.Available, PG: d.engine.PG, Nas: d.nasMgr, DataDir: d.cfg.DataDir,
		Deploying:       d.engine.Deploying,
		ExecInApp:       d.engine.ExecInApp,
		AppContainers:   d.engine.AppContainers,
		FetchDescriptor: d.bk.Descriptor,
		BackupDir:       d.bk.Root,
		FilesRoot:       d.fm.Root,
		FilesOwner:      d.fm.Owner,
		FolderBytes:     d.fm.FolderBytes,
		SecretValue:     vault.Secrets{Store: st, Vault: d.vlt}.Get,
		FogdPort:        d.engine.FogdPort,
		RulesRefused:    d.engine.RulesRefused,
		SecretsMissing:  d.engine.SecretsMissing,
		Waiting:         d.engine.Waiting,
		Apps:            appcall.New(d.engine.AppEndpoints),

		BuildCachesFailing: d.jan.BuildersFailing,
	}
	if b := d.engine.Builder; b != nil {
		d.iss.RepoFile = func(app, name string) ([]byte, error) {
			return build.ReadCheckoutFile(b.CheckoutDir(app), name)
		}
	}
	// The server holds the catalogs, and is built after the scanner.
	d.iss.CatalogManifest = func(app store.App, current *apps.AppSpec) (*apps.AppSpec, string, bool) {
		if d.api == nil {
			return nil, "", false
		}
		return d.api.CatalogManifest(app, current)
	}
	d.iss.Asked = func(app store.App, current *apps.AppSpec) []string {
		if d.api == nil {
			return nil
		}
		return d.api.AskedEnv(&app, current)
	}
	d.iss.Wants = func(app store.App) ([]string, error) {
		if d.api == nil {
			return nil, errors.New("the server isn't up yet")
		}
		return d.api.WantedApps(&app)
	}
	d.iss.SettingUp = func() bool { return d.api != nil && d.api.SetupInstalling() }
}

// wireHooks connects components that react to each other: an app change
// re-renders the proxy and ports, a Files root move redeploys the apps that
// mount it, and a NAS share mounting late restarts the apps that need it.
func (d *daemon) wireHooks() {
	engine, fm, log := d.engine, d.fm, d.log
	engine.OnChange = func(ctx context.Context) {
		// First, any app holding a port of fog's is stopped: at boot Docker
		// started the apps before fogd, and one may have taken Caddy's.
		engine.ReclaimFogPorts(ctx)
		if err := d.px.Apply(ctx); err != nil {
			log.Error("proxy apply", "err", err)
		}
		// The apply may have recreated the proxy, which then sits on none of
		// the apps' own networks until it is put back.
		if err := engine.ReconcileNetworks(ctx, nil); err != nil {
			log.Warn("app networks", "err", err)
		}
		d.fwd.Reconcile(ctx)
	}
	// After the root moves, every running app that mounts a Files folder
	// is redeployed so its compose file binds the folder where it is now.
	// Aside from the move's job, which goes straight on to re-index.
	fm.OnRootMoved = func() { d.spawn("files root redeploy", engine.RedeployFilesApps) }
	// A NAS share that mounts after Docker already started the apps on it
	// restarts them, so they bind the share rather than the bare directory.
	// The NAS manager already calls this on a goroutine of its own.
	d.nasMgr.OnLateMount = func(sh store.NasShare) {
		d.track("late mount restart", func(ctx context.Context) {
			engine.RestartAppsUnder(ctx, sh.MountPoint, sh.Name)
			// Apps or Content placed on that share bind now, and the apps
			// in them restart the same way.
			for _, mp := range fm.EnsurePlacements(ctx) {
				engine.RestartAppsUnder(ctx, mp, sh.Name)
			}
		})
	}
}

// wirePGUpgrader builds the Postgres major upgrade. Its hooks are the only
// place fog stops every database-backed app at once: the cluster must have
// no writers between the inventory and the dump, and the apps must come
// back whether the move succeeded or rolled back.
func (d *daemon) wirePGUpgrader() {
	engine := d.engine
	d.pgUpgrader = &pg.Upgrader{PG: engine.PG, Hooks: pg.UpgradeHooks{
		Busy:         engine.DeployingAny,
		StopApps:     engine.StopPostgresApps,
		StartApps:    engine.StartPostgresApps,
		AfterUpgrade: func() { d.iss.Sweep(d.ctx) },
	}}
	// The cluster an upgrade sets aside may be put back until it finishes:
	// the janitor's clock on it starts only once nothing is running.
	if d.jan != nil {
		up := d.pgUpgrader
		d.jan.PGUpgrading = func() bool { return up.Status().Running }
	}
}

// wireHTTP builds the API and the HTTP server in front of it.
func (d *daemon) wireHTTP() {
	d.push = server.NewPushSender(d.st, d.vlt, d.notifier.SendTo, d.log)
	d.push.Offline = d.conn.Offline
	d.api = server.New(d.cfg, d.st, server.Deps{
		Vault: d.vlt, Docker: d.docker, Engine: d.engine, Proxy: d.px,
		Backup: d.bk, Updates: d.upd, Updater: d.updater, Tunnel: d.tun, VPN: d.vpnMgr,
		Janitor: d.jan, Nas: d.nasMgr, Metrics: d.sampler, Flare: d.flareFwd, Fed: d.fedSvc,
		Feedback: d.feedbackFwd, LogRing: d.logRing,
		Issues: d.iss, PGUpgrader: d.pgUpgrader, Files: d.fm, FilesFed: d.ffed, Offsite: d.off, Connectivity: d.conn, HomeDNS: d.home, PGWatch: d.pgw,
		DNS: d.dns, Events: d.events, Keys: d.keys,
		Push: d.push,
	}, d.log)
	// The server's ends of the callbacks the components make into it.
	hooks := d.api.Hooks()
	// Peers learn what became of the reports they relayed here.
	d.fedSvc.FeedbackFor = hooks.FeedbackFor
	d.fedSvc.OnFeedback = hooks.OnFeedback
	d.ffed.AppNotify = hooks.FilesChanged
	d.engine.OnSpecChanged = hooks.SpecChanged
	// A deploy tells the providers the app is connected to what it sends.
	d.engine.SyncSignals = hooks.SyncSignals
	d.srv = &http.Server{
		Addr:              d.cfg.ListenAddr,
		Handler:           d.api.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		// IdleTimeout reclaims keep-alive connections a client has stopped
		// using; without it they sat open indefinitely.
		//
		// Neither ReadTimeout nor WriteTimeout is set, and that is deliberate.
		// Both put a deadline on the whole request or response, and this server
		// streams container logs and hijacks connections for interactive
		// terminal sessions that are meant to stay open as long as the operator
		// wants. A hijacked connection inherits the read deadline, so a
		// ReadTimeout here would kill `docker exec` sessions mid-use. Request
		// bodies are already bounded by MaxBytesReader.
		IdleTimeout: 120 * time.Second,
	}
}
