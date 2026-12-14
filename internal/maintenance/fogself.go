package maintenance

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/bootmark"
	"gitea.lan/matthew/fog/internal/build"
	"gitea.lan/matthew/fog/internal/downstream"
	"gitea.lan/matthew/fog/internal/execx"
	"gitea.lan/matthew/fog/internal/fsx"
	"gitea.lan/matthew/fog/internal/selfupdate"
	"gitea.lan/matthew/fog/internal/store"
	"gitea.lan/matthew/fog/internal/vault"
)

// Fog itself is patched like an app: a downstream repository of its own
// source, a stack on the release it runs, a restack onto each new release.
// What differs is the last step. fogd isn't a container, so a stack is
// built here into a fogd binary, signed with a key only this server holds,
// and installed through self-update's own swap, with the guard that puts
// the previous fogd back when the new one doesn't come up.
const (
	// FogApp is the name fog goes by on the Maintenance page and in cases.
	FogApp = "fog"
	// fogComponent names its build checkout and downstream repository; no
	// app can take a name that starts with a dot.
	fogComponent = ".fog"

	SettingFogRepo = "maintenance_fog_repo"
	DefaultFogRepo = "https://github.com/fogapp/fog.git"
	secretFogKey   = "maintenance_fog_local_key"
)

// Self is fog's own entry in Maintenance.
type Self struct {
	Store   *store.Store
	Vault   vault.Cipher
	Builder *build.Builder
	Updater *selfupdate.Updater
	// Version is the running fogd's version (config.Version).
	Version string
	DataDir string
	// build turns a checkout into a fogd binary at out; docker by default.
	build func(ctx context.Context, checkout, out, version string, log io.Writer) error
	// Exit is how an install hands over to systemd; nil exits the process
	// after marking the stop clean (bootmark).
	Exit func(int)

	mu    sync.Mutex
	state BuildState
}

// BuildState is the last build of fog, as the page shows it.
type BuildState struct {
	Running bool   `json:"running"`
	Version string `json:"version,omitempty"`
	Error   string `json:"error,omitempty"`
	Log     string `json:"log,omitempty"`
	At      string `json:"at,omitempty"`
}

// localSuffix marks a fogd built here: vX.Y.Z+fog.<stack>.
var localRE = regexp.MustCompile(`\+fog\.([0-9a-f]{7,40})$`)

// releaseOf is the release a version is or was built on.
func releaseOf(v string) string { return localRE.ReplaceAllString(v, "") }

func (s *Self) repo() string {
	if v, _ := s.Store.GetSetting(SettingFogRepo); v != "" {
		return v
	}
	return DefaultFogRepo
}

func (s *Self) checkout() string { return s.Builder.CheckoutDir(fogComponent) }

// running is the commit the running fogd was built from: its stack, for a
// fogd built here, else its release's tag. "" before the source is fetched.
func (s *Self) running(ctx context.Context) string {
	if m := localRE.FindStringSubmatch(s.Version); m != nil {
		if d := s.Builder.Downstream.Get(fogComponent); d != nil {
			if c := downstream.Resolve(ctx, d.Path(), m[1]); c != "" {
				return c
			}
		}
	}
	return downstream.Resolve(ctx, s.checkout(), "refs/tags/"+releaseOf(s.Version))
}

// App is fog as the patch and case machinery sees an app: a git source and
// the commit it runs.
func (s *Self) App(ctx context.Context) (*store.App, *apps.AppSpec) {
	return &store.App{Name: fogComponent, DeployedCommit: s.running(ctx)},
		&apps.AppSpec{Source: apps.Source{Type: "git", Repo: s.repo(), Branch: "main"}, UpdatePolicy: "manual"}
}

// Fetch brings fog's source down, or up to date, without building it.
func (s *Self) Fetch(ctx context.Context) error {
	if _, err := os.Stat(filepath.Join(s.checkout(), ".git")); err != nil {
		if _, err := s.Builder.Fetch(ctx, fogComponent, s.repo(), "main", "", io.Discard); err != nil {
			return err
		}
	} else if err := s.Builder.RefreshUpstream(ctx, fogComponent, s.repo(), "main", ""); err != nil {
		return err
	}
	return s.Builder.FetchTags(ctx, fogComponent, "")
}

// Drift is fog's own drift: the releases since the one it runs, and its
// local patches.
func (s *Self) Drift(ctx context.Context) AppDrift {
	app, spec := s.App(ctx)
	d := AppDrift{App: FogApp, Repo: spec.Source.Repo, Branch: releaseOf(s.Version), Policy: "manual",
		Deployed: app.DeployedCommit, Base: app.DeployedCommit,
		Incoming: []downstream.Commit{}, Patches: []downstream.Patch{}, Mods: []downstream.Mod{}}
	if d.Deployed == "" {
		d.Note = "fog's source hasn't been fetched yet"
		return d
	}
	tag, latest := downstream.LatestTag(ctx, s.checkout())
	d.Upstream = latest
	if r := s.Builder.Downstream.Get(fogComponent); r != nil {
		d.Conflict = r.LastConflict()
		d.Mods = r.Mods(ctx)
		if r.Patched(ctx) {
			d.Base = r.Base(ctx)
			d.Pending = r.Local(ctx) != d.Deployed
			if p, err := r.Patches(ctx); err == nil {
				d.Patches = p
			}
		}
	}
	if st := s.Build(); st.At != "" {
		d.Build = &st
	}
	if latest != "" && latest != d.Base {
		d.Incoming, _ = downstream.Log(ctx, s.checkout(), d.Base, latest, incomingShown)
		d.IncomingCount = downstream.Count(ctx, s.checkout(), d.Base, latest)
		if d.IncomingCount > 0 {
			d.Note = "release " + tag + " is out"
		}
	}
	return d
}

// LocalChanges is selfupdate's guard: a fogd with local patches takes a
// new release only by rebuilding them onto it.
func (s *Self) LocalChanges() string {
	r := s.Builder.Downstream.Get(fogComponent)
	if r == nil || !r.Patched(context.Background()) {
		return ""
	}
	return "fog runs local patches, and installing a release as it is would drop them. Update fog from Maintenance instead: it rebuilds the patches onto the new release."
}

// Build is the last build's state.
func (s *Self) Build() BuildState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

// ErrNoFogPatches is a build asked for with nothing to build: a fogd with no
// local patches updates the ordinary way.
var ErrNoFogPatches = errors.New("fog has no local patches; it updates from its releases as it is")

// BuildAndInstall builds fog's stack and installs it, in the background.
// With latest, the stack first moves onto the newest release. onInstall
// runs just before fog hands over to the new binary.
func (s *Self) BuildAndInstall(ctx context.Context, latest bool, actor string, onInstall func(version string)) error {
	r := s.Builder.Downstream.Get(fogComponent)
	if r == nil || !r.Patched(ctx) {
		return ErrNoFogPatches
	}
	s.mu.Lock()
	if s.state.Running {
		s.mu.Unlock()
		return errors.New("fog is already being built")
	}
	s.state = BuildState{Running: true, At: time.Now().UTC().Format(time.RFC3339)}
	s.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Minute)
		defer cancel()
		var log bytes.Buffer
		version, err := s.buildAndInstall(ctx, latest, actor, &log, onInstall)
		s.mu.Lock()
		s.state.Running, s.state.Version, s.state.Log = false, version, clip(log.String(), 16<<10)
		if err != nil {
			s.state.Error = err.Error()
		}
		s.mu.Unlock()
	}()
	return nil
}

func (s *Self) buildAndInstall(ctx context.Context, latest bool, actor string, log io.Writer, onInstall func(string)) (string, error) {
	if err := s.Fetch(ctx); err != nil {
		return "", err
	}
	tag := releaseOf(s.Version)
	unlock := s.Builder.Downstream.Lock(fogComponent)
	r := s.Builder.Downstream.Get(fogComponent)
	if latest {
		t, commit := downstream.LatestTag(ctx, s.checkout())
		if commit != "" && commit != r.Base(ctx) {
			r.FetchFrom(ctx, s.checkout())
			res, err := r.Restack(ctx, commit, true)
			if err == nil && res.Conflict != nil {
				err = fmt.Errorf("“%s” doesn't apply to %s (conflicts in %s); open a case from the conflict to port it", res.Conflict.Subject, t, strings.Join(res.Conflict.Files, ", "))
			}
			if err != nil {
				unlock()
				return "", err
			}
			fmt.Fprintf(log, "moved %d local patch(es) onto %s\n", len(res.Kept), t)
		}
		if t != "" {
			tag = t
		}
	}
	stack := r.Local(ctx)
	unlock()
	version := tag + "+fog." + stack[:12]
	checked, err := s.Builder.Fetch(ctx, fogComponent, s.repo(), "main", "", log)
	if err != nil {
		return version, err
	}
	if checked != stack {
		return version, fmt.Errorf("the checkout landed on %.12s, not the stack %.12s", checked, stack)
	}
	out := filepath.Join(s.DataDir, "maintenance", "fog-build")
	if err := os.MkdirAll(out, 0o700); err != nil {
		return version, err
	}
	bin := filepath.Join(out, "fogd")
	os.Remove(bin)
	builder := s.build
	if builder == nil {
		builder = dockerBuildFogd
	}
	if err := builder(ctx, s.checkout(), out, version, log); err != nil {
		return version, err
	}
	if err := s.sign(bin, version, stack); err != nil {
		return version, err
	}
	if err := s.verify(bin, version); err != nil {
		return version, err
	}
	if s.Updater == nil {
		return version, errors.New("there is no updater to install with")
	}
	if onInstall != nil {
		onInstall(version)
	}
	s.Store.Audit(actor, "maintenance.fog.install", version, store.AuditDetail(map[string]any{"stack": stack}))
	exit := s.Exit
	if exit == nil {
		// A deliberate hand-over to systemd: mark the stop clean first, or
		// the new fogd files "Recovered from an unexpected shutdown".
		exit = func(code int) {
			bootmark.EndClean(s.DataDir)
			os.Exit(code)
		}
	}
	// The swap copied the binary into place and is about to hand over: the
	// build's own copy, a whole fogd, is no use to anyone after. (Should the
	// new fogd not come up, the guard puts back the previous one, not this.)
	return version, s.Updater.ApplyLocal(ctx, bin, version, func(code int) {
		removeBuildOutput(bin)
		exit(code)
	})
}

// removeBuildOutput deletes a built fogd and the manifest signed for it.
func removeBuildOutput(bin string) {
	for _, p := range []string{bin, bin + ".json", bin + ".json.sig"} {
		os.Remove(p)
	}
}

// localManifest is what fog signs about a fogd it built: the version, the
// stack it came from, and the binary's digest.
type localManifest struct {
	Version  string `json:"version"`
	Stack    string `json:"stack"`
	SHA256   string `json:"sha256"`
	IssuedAt int64  `json:"issued_at"`
}

func (s *Self) key() (ed25519.PrivateKey, error) {
	seed, err := (vault.Secrets{Store: s.Store, Vault: s.Vault}).GetOrMint(0, secretFogKey, func() (string, error) {
		_, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return "", err
		}
		return base64.StdEncoding.EncodeToString(priv.Seed()), nil
	})
	if err != nil {
		return nil, err
	}
	raw, err := base64.StdEncoding.DecodeString(seed)
	if err != nil || len(raw) != ed25519.SeedSize {
		return nil, errors.New("fog's local release key is unreadable")
	}
	return ed25519.NewKeyFromSeed(raw), nil
}

// sign writes fogd.json and fogd.json.sig beside the binary, signed with
// the server's own key: a binary changed between the build and the install
// (the build container had the directory) is refused at install.
func (s *Self) sign(bin, version, stack string) error {
	sum, err := fsx.FileSHA256(bin)
	if err != nil {
		return fmt.Errorf("the build left no fogd: %w", err)
	}
	body, _ := json.Marshal(localManifest{Version: version, Stack: stack, SHA256: sum, IssuedAt: time.Now().Unix()})
	k, err := s.key()
	if err != nil {
		return err
	}
	if err := os.WriteFile(bin+".json", body, 0o600); err != nil {
		return err
	}
	return os.WriteFile(bin+".json.sig", []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(k, body))), 0o600)
}

func (s *Self) verify(bin, version string) error {
	body, err := os.ReadFile(bin + ".json")
	if err != nil {
		return err
	}
	sig, err := os.ReadFile(bin + ".json.sig")
	if err != nil {
		return err
	}
	k, err := s.key()
	if err != nil {
		return err
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sig)))
	if err != nil || !ed25519.Verify(k.Public().(ed25519.PublicKey), body, raw) {
		return errors.New("the built fogd's manifest isn't signed by this server's key")
	}
	var m localManifest
	if err := json.Unmarshal(body, &m); err != nil || m.Version != version {
		return errors.New("the built fogd's manifest doesn't match the build")
	}
	sum, err := fsx.FileSHA256(bin)
	if err != nil || !strings.EqualFold(sum, m.SHA256) {
		return errors.New("the built fogd isn't the one that was signed")
	}
	return nil
}

// The images fogd is built with.
const (
	fogNodeImage = "node:22"
	fogGoImage   = "golang:1.26"
)

// dockerBuildFogd builds fogd the way the Makefile does, in two throwaway
// containers over the checkout: the frontend with node, then the binary
// with Go, for this machine's architecture. Both need the network, for
// npm's and Go's module downloads; neither sees anything but the checkout
// and the output directory.
//
// Nothing the build needed stays behind: node_modules (hundreds of MB,
// which npm ci makes afresh every build anyway) goes inside the container
// that made it, as root files the container must remove; and an image
// pulled for the build goes after it — one that was here already, used by
// something else, stays.
func dockerBuildFogd(ctx context.Context, checkout, out, version string, log io.Writer) error {
	var pulled []string
	for _, img := range []string{fogNodeImage, fogGoImage} {
		if _, err := execx.Output(ctx, "docker", "image", "inspect", "--format", "{{.Id}}", img); err != nil {
			pulled = append(pulled, img)
		}
	}
	defer func() {
		for _, img := range pulled {
			// Not forced: docker refuses an image a container uses, so one
			// another app took up meanwhile stays.
			execx.Output(context.WithoutCancel(ctx), "docker", "image", "rm", img)
		}
	}()
	steps := [][]string{
		{"run", "--rm", "-v", checkout + ":/src", "-w", "/src", fogNodeImage,
			"sh", "-c", "npm --prefix frontend ci --no-audit --no-fund && npm --prefix frontend run build; " +
				"rc=$?; rm -rf frontend/node_modules; exit $rc"},
		{"run", "--rm", "-v", checkout + ":/src", "-v", out + ":/out", "-w", "/src",
			"-e", "CGO_ENABLED=0", "-e", "GOOS=linux", "-e", "GOARCH=" + runtime.GOARCH, fogGoImage,
			"go", "build", "-trimpath", "-buildvcs=false",
			"-ldflags", "-s -w -X gitea.lan/matthew/fog/internal/config.Version=fogd-version=" + version,
			"-o", "/out/fogd", "./cmd/fogd"},
	}
	for _, args := range steps {
		fmt.Fprintf(log, "$ docker %s\n", strings.Join(args, " "))
		cmd := execx.Command(ctx, "docker", args...)
		cmd.Stdout, cmd.Stderr = log, log
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("building fogd failed (the log says where)")
		}
	}
	return nil
}

// Restack moves fog's stack onto the newest release.
func (s *Self) Restack(ctx context.Context, apply bool) (*downstream.RestackResult, error) {
	if err := s.Fetch(ctx); err != nil {
		return nil, err
	}
	defer s.Builder.Downstream.Lock(fogComponent)()
	r := s.Builder.Downstream.Get(fogComponent)
	if r == nil || !r.Patched(ctx) {
		return nil, nil
	}
	_, commit := downstream.LatestTag(ctx, s.checkout())
	if commit == "" || commit == r.Base(ctx) {
		return nil, nil
	}
	if err := r.FetchFrom(ctx, s.checkout()); err != nil {
		return nil, err
	}
	res, err := r.Restack(ctx, commit, apply)
	return &res, err
}

// IsFog reports whether an app name is fog's own component.
func IsFog(name string) bool { return name == FogApp || name == fogComponent }
