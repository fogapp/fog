package build

// Build cache isolation. A Dockerfile's RUN --mount=type=cache mounts a
// directory the builder keeps between builds — shared by every build on the
// builder, keyed by nothing more than its target path. A malicious repo
// could fill /root/.npm with what another app's build then installed. So
// each app builds on a BuildKit builder of its own (docker buildx, the
// docker-container driver), whose cache is that builder's alone.
//
// Each builder also sits on a network of its own (fog-build-<app>), not
// Docker's default bridge: a RUN step keeps BuildKit's default capabilities,
// NET_RAW and MKNOD among them — BuildKit has no setting that drops them —
// so on a shared bridge one app's Dockerfile could ARP-spoof, or simply
// reach, another app's builder mid-build. And each RUN step gets a network
// namespace of its own behind a bridge inside the builder (BuildKit's
// bridge worker network), rather than the builder's own: what a RUN step
// can forge stays on that inner bridge, whose only other members are the
// same app's steps.
//
// Each builder also gets a buildkitd.toml of fog's (builderConfig): its own
// garbage collection keeps cache mounts — a Go build cache, npm's and
// bundler's downloads — for a month rather than BuildKit's default two
// days and half a gigabyte, so a Dockerfile that uses them gains from it.
// How much of the disk the caches may hold is the janitor's to decide, for
// all the builders together (internal/janitor/builders.go). It also names the
// one registry a builder may ask over plain HTTP (plainHTTPHost).
//
// Where that can't be had (no buildx plugin, or its builder image can't be
// fetched), fog falls back to the shared builder — one build at a time, and
// every cache mount emptied before each — so a cache still can't carry
// anything from one app's build to another's, only build more slowly.

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"gitea.lan/matthew/fog/internal/dockerx"
	"gitea.lan/matthew/fog/internal/execx"
	"gitea.lan/matthew/fog/internal/fsx"
)

// BuilderPrefix starts the name of every builder fog makes, and of its
// network: the janitor finds them by it.
const BuilderPrefix = "fog-build-"

// BuilderName is the buildx builder an app's builds run on.
func BuilderName(app string) string { return BuilderPrefix + app }

// sharedMu serialises builds on the shared builder in the fallback.
var sharedMu sync.Mutex

// isolate answers the docker arguments that start an isolated build of app
// ("buildx build --builder … --load", or "build" on the fallback) and what
// to call when the build is done.
func (b *Builder) isolate(ctx context.Context, app string, log io.Writer) ([]string, func()) {
	ensure := b.ensureBuilder
	if ensure == nil {
		ensure = func(ctx context.Context, app string) error {
			var registry string
			if b.Source != nil {
				registry = plainHTTPHost(b.Source())
			}
			return ensureBuilder(ctx, app, filepath.Join(b.DataDir, "builds", "buildkitd.toml"), registry)
		}
	}
	err := ensure(ctx, app)
	if err == nil {
		// Stopped once the build is done: a running builder holds a few
		// hundred megabytes, and one per git app adds up to gigabytes on a
		// server that builds each a few times a month. Its cache is kept,
		// and the next build on it boots it again. The deploy holds the
		// app's lock, as the janitor does, so no other build is on it.
		return []string{"buildx", "build", "--builder", BuilderName(app), "--load"}, func() {
			ctx := context.WithoutCancel(ctx)
			if b.Trim != nil {
				trimCtx, cancel := context.WithTimeout(ctx, time.Minute)
				b.Trim(trimCtx, app)
				cancel()
			}
			stopBuilder(ctx, app)
		}
	}
	fmt.Fprintf(log, "note: no builder of %s's own (%v); building on the shared one, its cache emptied first\n", app, err)
	sharedMu.Lock()
	pruneCacheMounts(ctx)
	return []string{"build"}, func() {
		pruneCacheMounts(context.WithoutCancel(ctx))
		sharedMu.Unlock()
	}
}

// BuilderLabel marks a builder's network as fog's, naming its app.
const BuilderLabel = "fog.build"

// builderFlags are buildkitd's: every RUN step in a namespace of its own on
// the builder's inner bridge.
const builderFlags = "--oci-worker-net bridge"

// builderVersion names the builder fog makes now: a driver option of the
// builder's (env.FOG_BUILDER, which buildkitd ignores), so a builder made by
// an older fog — on Docker's default bridge, or without builderConfig — is
// told apart and made again. Bump it when builderConfig or the flags change.
const builderVersion = "3"

// builderConfig is the buildkitd.toml every app's builder runs with. Naming
// any policy replaces all of BuildKit's defaults, so the last two restate
// them, but for the free space they ask for. Each builder sees only its own
// cache and the whole disk, and to free what the disk lacks it gives up all
// it has: BuildKit's 20% had every builder on a disk 83% full empty itself as
// it booted, before each build. So minFreeSpace is only the last resort of a
// disk about to fill, and an amount rather than a share, which on a large
// disk is far from full. Keeping room before that is the janitor's.
const builderConfig = `# Written by fog for every app's builder (internal/build/isolate.go).
[worker.oci]
  gc = true

  # The build contexts fog sends: only the latest few are any use.
  [[worker.oci.gcpolicy]]
    filters = ["type==source.local", "type==source.git.checkout"]
    keepDuration = "48h"
    maxUsedSpace = "512MB"

  # Cache mounts (RUN --mount=type=cache): an app deployed monthly still
  # finds its Go build cache and its downloaded packages.
  [[worker.oci.gcpolicy]]
    filters = ["type==exec.cachemount"]
    keepDuration = "720h"
    maxUsedSpace = "2GB"

  [[worker.oci.gcpolicy]]
    keepDuration = "1440h"
    maxUsedSpace = "50%"
    minFreeSpace = "5GB"

  [[worker.oci.gcpolicy]]
    all = true
    maxUsedSpace = "50%"
    minFreeSpace = "5GB"
`

// registryHost is a host, with or without a port, that is safe to write into
// a builder's config and its driver options as it stands.
var registryHost = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]*(:[0-9]{1,5})?$`)

// plainHTTPHost is the host of source, the address fog updates itself from,
// when that is plain HTTP, or "". A household's own git server is often HTTP
// only and keeps images too, and BuildKit asks any registry but localhost for
// HTTPS unless told otherwise. The operator has already told fog to use this
// one host over HTTP, so it is the only one builders are told of.
func plainHTTPHost(source string) string {
	u, err := url.Parse(source)
	if err != nil || u.Scheme != "http" || !registryHost.MatchString(u.Host) {
		return ""
	}
	return u.Host
}

// configFor is builderConfig, with registry (if any) asked over plain HTTP.
func configFor(registry string) string {
	if registry == "" {
		return builderConfig
	}
	return builderConfig + fmt.Sprintf(`
# The host fog updates from is plain HTTP, so images it keeps are too.
[registry.%q]
  http = true
`, registry)
}

// versionFor marks a builder made with configFor(registry): one made for
// another registry, or for none, is made again.
func versionFor(registry string) string {
	if registry == "" {
		return builderVersion
	}
	return builderVersion + "+" + registry
}

// ensureBuilder makes app's builder if it isn't there, on its own network
// and with configFor(registry) (written to configPath). One an older fog made
// is made again with its cache kept: what changed is how the builder runs,
// not what it has built.
func ensureBuilder(ctx context.Context, app, configPath, registry string) error {
	name := BuilderName(app)
	if out, err := execx.Output(ctx, "docker", "buildx", "inspect", name); err == nil {
		if builderCurrent(out, name, registry) {
			return nil
		}
		if _, err := execx.Output(ctx, "docker", "buildx", "rm", "--keep-state", "--force", name); err != nil {
			return fmt.Errorf("replacing %s, made by an older fog: %w", name, err)
		}
	}
	// On a subnet from fog's pool (dockerx), not Docker's default ones: a
	// network per git app would soon use those up.
	if _, err := execx.Output(ctx, "docker", "network", "inspect", name); err != nil {
		if _, err := dockerx.New().EnsureIsolatedNetwork(ctx, name, false, map[string]string{BuilderLabel: app}); err != nil {
			return fmt.Errorf("the builder's own network: %w", err)
		}
	}
	// buildx reads the file when it creates the builder and copies it in.
	if err := os.MkdirAll(filepath.Dir(configPath), 0o700); err != nil {
		return err
	}
	if err := fsx.WriteFileAtomic(configPath, []byte(configFor(registry)), 0o600); err != nil {
		return fmt.Errorf("writing the builder's config: %w", err)
	}
	_, err := execx.Output(ctx, "docker", "buildx", "create", "--name", name,
		"--driver", "docker-container", "--driver-opt", "network="+name,
		"--driver-opt", "env.FOG_BUILDER="+versionFor(registry),
		"--buildkitd-flags", builderFlags, "--buildkitd-config", configPath, "--bootstrap")
	return err
}

// builderCurrent reports whether buildx's description of builder name says
// it is the builder this fog makes: on its own network, every RUN step on
// the inner bridge, and made at builderVersion for registry.
func builderCurrent(inspect, name, registry string) bool {
	return strings.Contains(inspect, `network="`+name+`"`) && strings.Contains(inspect, builderFlags) &&
		strings.Contains(inspect, `env.FOG_BUILDER="`+versionFor(registry)+`"`)
}

// stopBuilder stops app's builder, keeping its cache.
func stopBuilder(ctx context.Context, app string) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	execx.Output(ctx, "docker", "buildx", "stop", BuilderName(app))
}

// pruneCacheMounts empties every cache mount on the shared builder.
func pruneCacheMounts(ctx context.Context) {
	execx.Output(ctx, "docker", "builder", "prune", "--force", "--filter", "type=exec.cachemount")
}

// RemoveBuilder deletes app's builder, its cache and its network, with the
// app.
func (b *Builder) RemoveBuilder(ctx context.Context, app string) {
	execx.Output(ctx, "docker", "buildx", "rm", "--force", BuilderName(app))
	execx.Output(ctx, "docker", "network", "rm", BuilderName(app))
}
