package selfupdate

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gitea.lan/matthew/fog/internal/store/storetest"
)

func compressed(t *testing.T, b string) string {
	t.Helper()
	var buf bytes.Buffer
	if err := CompressArtifact(&buf, strings.NewReader(b)); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

// A release whose manifest names a compressed twin is installed from it —
// the twin's relative URL resolved like any artifact's — and only the twin
// is fetched: here the plain file isn't even there.
func TestApplyInstallsTheCompressedArtifact(t *testing.T) {
	t.Parallel()

	const newBinary = "new binary, compressed on the way"
	z := compressed(t, newBinary)
	dir := t.TempDir()
	exe := filepath.Join(dir, "fogd")
	if err := os.WriteFile(exe, []byte("old binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	key := (&Updater{}).platformKey()
	mux := http.NewServeMux()
	signer := newSigner(t)
	signer.serve(mux, "/pub/latest.json", fmt.Sprintf(`{"version":"v9.9.9","issued_at":%d,"artifacts":{%q:{"url":"fogd-new","sha256":%q},%q:{"url":"fogd-new.zst","sha256":%q}}}`,
		time.Now().Unix(), key, sum(newBinary), key+CompressedSuffix, sum(z)))
	var plain atomic.Int32
	mux.HandleFunc("/pub/fogd-new", func(w http.ResponseWriter, r *http.Request) {
		plain.Add(1)
		http.NotFound(w, r)
	})
	mux.HandleFunc("/pub/fogd-new.zst", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(z)) })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	st, err := storetest.Open(filepath.Join(dir, "fog.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.SetSetting(SettingUpdateBaseURL, srv.URL+"/pub/latest.json"); err != nil {
		t.Fatal(err)
	}
	u := signer.updater()
	u.Store, u.exePath, u.version = st, exe, "v9.0.0"
	u.verify = func(string) error { return nil }
	u.arm = func(string, time.Duration) error { return nil }

	if err := u.Apply(context.Background(), func(int) {}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if b, _ := os.ReadFile(exe); string(b) != newBinary {
		t.Errorf("fogd = %q", b)
	}
	if n := plain.Load(); n != 0 {
		t.Errorf("the plain artifact was fetched %d times", n)
	}
	if temps := leftoverTemps(t, exe); len(temps) != 0 {
		t.Errorf("temp files left behind: %v", temps)
	}
}

// Whatever is wrong with the compressed twin, the plain file is installed
// instead, and nothing of the twin is left behind.
func TestCompressedArtifactFallsBackToThePlainFile(t *testing.T) {
	t.Parallel()

	const binary = "the real fogd"
	other := compressed(t, "some other fogd")
	for name, c := range map[string]struct{ served, sha string }{
		"wrong bytes":                {served: "<html>captive portal</html>", sha: sum(compressed(t, binary))},
		"decompresses to another":    {served: other, sha: sum(other)},
		"not zstd, but as published": {served: "plain text", sha: sum("plain text")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/fogd":
					w.Write([]byte(binary))
				case "/fogd.zst":
					w.Write([]byte(c.served))
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			m := &Manifest{Version: "v9.9.9", Artifacts: map[string]ManifestArtifact{
				"linux-amd64":                    {URL: srv.URL + "/fogd", SHA256: sum(binary)},
				"linux-amd64" + CompressedSuffix: {URL: srv.URL + "/fogd.zst", SHA256: c.sha},
			}}
			dst := filepath.Join(t.TempDir(), "fogd")
			got, err := (&Updater{}).fetchArtifact(context.Background(), m, "linux-amd64", dst)
			if err != nil {
				t.Fatalf("fetchArtifact: %v", err)
			}
			if b, _ := os.ReadFile(dst); string(b) != binary || got != sum(binary) {
				t.Errorf("staged %q (%s)", b, got)
			}
			if _, err := os.Stat(dst + CompressedSuffix); err == nil {
				t.Error("the compressed download was left behind")
			}
		})
	}
}

// signtool makes release artifacts with CompressArtifact: the same binary
// must always give the same bytes, or the release's digests would differ
// from one build of the directory to the next.
func TestCompressArtifactIsReproducible(t *testing.T) {
	t.Parallel()

	b := strings.Repeat("fogd ", 1<<16)
	if compressed(t, b) != compressed(t, b) {
		t.Error("two compressions of one binary differ")
	}
}
