package janitor

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gitea.lan/matthew/fog/internal/build"
	"gitea.lan/matthew/fog/internal/randx"
)

// The whole life of a build cache on a real BuildKit: built, sized, its
// builder stopped; booted, sized and stopped again by the janitor; and still
// there for the next build. The fakes in builders_test.go say what buildx
// does with a stopped builder, and this is what checks that they are right.
//
// Needs docker with buildx (a Linux Docker host; on a Mac with Colima, run
// it inside the VM); skipped without them.
func TestLiveBuildCacheOutlivesTheJanitor(t *testing.T) {
	if testing.Short() || exec.Command("docker", "buildx", "version").Run() != nil {
		t.Skip("needs docker buildx")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Minute)
	defer cancel()
	f := newReclaimFixture(t)
	app := "cache" + strings.ToLower(randx.Hex(3))
	f.app(app, `{"source":{"type":"git","repo":"https://example.com/x.git"}}`)
	b := &build.Builder{DataDir: f.dataDir, Trim: f.j.TrimBuilder}
	name := build.BuilderName(app)
	sha := "0123456789abcdef0123456789abcdef01234567"
	t.Cleanup(func() {
		b.RemoveBuilder(context.Background(), app)
		exec.Command("docker", "rmi", "-f", "fog/"+app+":"+sha[:12]).Run()
	})
	// Only this test's builder: the pass removes those of apps it doesn't
	// know, and the machine may have others.
	f.j.runDocker = func(ctx context.Context, args ...string) (string, error) {
		switch strings.Join(args[:2], " ") {
		case "buildx ls":
			return name, nil
		case "network ls":
			return "", nil
		case "builder prune":
			t.Errorf("pruned the machine's own builder: %q", args)
			return "", nil
		}
		return (&Janitor{}).docker(ctx, args...)
	}
	f.j.diskSpace = func(string) (int64, int64, error) { return 300 * gb, 300 * gb, nil }

	repo := b.CheckoutDir(app)
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	const install = "RUN head -c 50000000 /dev/urandom > /installed"
	os.WriteFile(filepath.Join(repo, "Dockerfile"), []byte("FROM alpine:3.20\n"+install+"\nCOPY code /code\nRUN cat /code\n"), 0o644)
	// installRan builds a new commit and tells whether its install step,
	// which nothing in the commit touches, ran again.
	installRan := func(code string) bool {
		t.Helper()
		os.WriteFile(filepath.Join(repo, "code"), []byte(code), 0o644)
		var log bytes.Buffer
		if _, err := b.Build(ctx, app, sha, "", nil, &log); err != nil {
			t.Fatalf("%v\n%s", err, log.String())
		}
		for _, s := range build.Steps(log.String()) {
			if s.Instruction() == install {
				return !s.Cached
			}
		}
		t.Fatalf("no install step in the log:\n%s", log.String())
		return false
	}
	running := func() bool {
		out, _ := f.j.docker(ctx, "buildx", "inspect", name)
		return runningRE.MatchString(out)
	}

	if !installRan("one") {
		t.Fatal("the first build found a cache")
	}
	sized := f.j.builderRecords()[app].Bytes
	if sized < 50_000_000 {
		t.Fatalf("after the build the builder was sized at %d bytes", sized)
	}
	if running() {
		t.Fatal("the builder runs on after its build")
	}

	// With no size on record the janitor has to boot the stopped builder.
	f.j.updateRecords(func(recs map[string]builderRecord) { delete(recs, app) })
	f.j.pruneBuilders(ctx)
	if got := f.j.builderRecords()[app].Bytes; got < 50_000_000 {
		t.Fatalf("the janitor sized the stopped builder at %d bytes, the build at %d", got, sized)
	}
	if running() {
		t.Fatal("the janitor left the builder running")
	}
	// BuildKit collects garbage a second after it boots; let it.
	f.j.onBuilder(ctx, app, f.j.builderRecords()[app], func(ctx context.Context, name string) int64 {
		time.Sleep(4 * time.Second)
		return f.j.builderUsage(ctx, name)
	}, "")
	if installRan("two") {
		t.Fatal("a build after the janitor's pass ran the install step again")
	}

	// And a cut takes the cache of a stopped builder.
	f.j.onBuilder(ctx, app, f.j.builderRecords()[app], func(ctx context.Context, name string) int64 {
		return f.j.cutBuilder(ctx, name, 0)
	}, "")
	if got := f.j.builderRecords()[app].Bytes; got >= 50_000_000 {
		t.Fatalf("still holds %d bytes after the cut", got)
	}
	if !installRan("three") {
		t.Fatal("the install step came from a cache that was cut")
	}
}
