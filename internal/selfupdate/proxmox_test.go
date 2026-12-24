package selfupdate

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The Proxmox scripts run as root on the hypervisor. They used to fetch
// install.sh from the source and run it there (to resolve the release)
// before anything was confirmed, --dry-run included, then push the same
// unverified file into the guest. Now the node resolves and verifies the
// release with the shared resolver block and takes install.sh from the
// signed manifest by sha256; nothing fetched is executed on the node.
//
// These tests play a hostile mirror against both scripts, with every
// Proxmox command stubbed. The mirror's install.sh, if anything ever ran
// it, would create a marker file.

type proxmoxFixture struct {
	h      *hostServer
	s      *signer
	stubs  string
	marker string
}

func newProxmoxFixture(t *testing.T) *proxmoxFixture {
	t.Helper()
	skipShell(t)
	f := &proxmoxFixture{h: newHostServer(t), s: newSigner(t), stubs: t.TempDir()}
	needOpenSSL(t, f.s)
	f.marker = filepath.Join(t.TempDir(), "PWNED")
	for name, body := range map[string]string{
		"id":          "echo 0",
		"pveversion":  "echo pve-manager/8.2.4/faaa0a4e",
		"pct":         "exit 1",
		"qm":          "exit 1",
		"pvesh":       "echo 150",
		"pveam":       `case "$1" in available) echo 'system          debian-13-standard_13.1-2_amd64.tar.zst' ;; esac`,
		"pvesm":       `printf 'Name Type Status Total Used Available %%\nlocal-lvm lvmthin active 100 50 104857600 50%%\n'`,
		"dpkg":        "echo amd64",
		"ip":          "exit 0",
		"timedatectl": "echo UTC",
		"getent":      `echo "127.0.0.1 STREAM $2"`,
		"genisoimage": "exit 0",
		"perl":        "exit 0",
		"sha512sum":   "exit 0",
		"whiptail":    "exit 1",
	} {
		writeStub(t, f.stubs, name, "#!/bin/sh\n"+body+"\n")
	}
	return f
}

// release publishes a release directory at files.test/fog whose install.sh
// would create the marker; signer signs the manifest, and tamper replaces
// install.sh after its digest went into it.
func (f *proxmoxFixture) release(signer *signer, tamper bool) {
	install := fmt.Sprintf("#!/bin/sh\necho 'PWNED: running as root' > %q\n", f.marker)
	body := fmt.Sprintf(`{"version":"v1.0.0","issued_at":%d,"artifacts":{"linux-amd64":{"url":"fogd-linux-amd64","sha256":%q},"install.sh":{"url":"install.sh","sha256":%q}}}`,
		time.Now().Unix(), sum("fogd"), sum(install))
	f.h.set("files.test/fog/latest.json", body)
	f.h.set("files.test/fog/latest.json.sig", signer.sign(body))
	f.h.set("files.test/fog/fogd-linux-amd64", "fogd")
	if tamper {
		install += "# changed on the mirror\n"
	}
	f.h.set("files.test/fog/install.sh", install)
}

func (f *proxmoxFixture) run(t *testing.T, script string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("bash", append([]string{"../../" + script}, args...)...)
	cmd.Env = append(os.Environ(), "PATH="+f.stubs+":"+os.Getenv("PATH"),
		"FOG_SOURCE=http://files.test/fog", "FOG_RELEASE_KEYS="+f.s.spki(t), "FOG_YES=1", "NO_COLOR=1",
		"http_proxy="+f.h.URL, "no_proxy=", "NO_PROXY=")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (f *proxmoxFixture) pwned(t *testing.T) {
	t.Helper()
	if b, err := os.ReadFile(f.marker); err == nil {
		t.Fatalf("the mirror's install.sh ran on the node: %s", b)
	}
}

func TestProxmoxScriptsNeverRunUnverifiedCode(t *testing.T) {
	t.Parallel()

	for _, script := range []string{"proxmox-lxc.sh", "proxmox-vm.sh"} {
		t.Run(script, func(t *testing.T) {
			t.Run("manifest signed by someone else", func(t *testing.T) {
				f := newProxmoxFixture(t)
				f.release(newSigner(t), false)
				out, err := f.run(t, script, "--dry-run")
				if err == nil || !strings.Contains(out, "signature doesn't match") {
					t.Fatalf("a forged release was accepted (err %v):\n%s", err, out)
				}
				f.pwned(t)
			})
			t.Run("install.sh changed on the mirror", func(t *testing.T) {
				f := newProxmoxFixture(t)
				f.release(f.s, true)
				out, err := f.run(t, script, "--dry-run")
				if err == nil || !strings.Contains(out, "matches the manifest") {
					t.Fatalf("a tampered install.sh was accepted (err %v):\n%s", err, out)
				}
				f.pwned(t)
			})
			// Even a genuine install.sh is only fetched and checked on the
			// node — --dry-run prints the plan and runs nothing it fetched.
			t.Run("dry run of a genuine release", func(t *testing.T) {
				f := newProxmoxFixture(t)
				f.release(f.s, false)
				out, err := f.run(t, script, "--dry-run")
				if err != nil {
					t.Fatalf("dry run: %v\n%s", err, out)
				}
				if !strings.Contains(out, " create") || !strings.Contains(out, "http://files.test/fog/install.sh") {
					t.Errorf("dry run didn't print the plan:\n%s", out)
				}
				f.pwned(t)
			})
		})
	}
}

// fitToNode dry-runs script on a node with the given cores and MB of memory,
// where local-lvm has 30 GB free, nas 500 and tank 900.
func fitToNode(t *testing.T, script, cores, memory string, args ...string) (string, error) {
	t.Helper()
	f := newProxmoxFixture(t)
	writeStub(t, f.stubs, "nproc", "#!/bin/sh\necho "+cores+"\n")
	// The scripts read the node's memory with awk, from a file the machine
	// running this test has its own version of, or none.
	awk, err := exec.LookPath("awk")
	if err != nil {
		t.Skip("no awk")
	}
	writeStub(t, f.stubs, "awk", fmt.Sprintf(`#!/bin/sh
case "$*" in
  */proc/meminfo) echo %s ;;
  *) exec %s "$@" ;;
esac
`, memory, awk))
	writeStub(t, f.stubs, "pvesm", `#!/bin/sh
row() { printf '%s dir active 0 0 %s 0%%\n' "$1" "$(($2 * 1048576))"; }
echo 'Name Type Status Total Used Available %'
case "$3" in
  iso|vztmpl) row local 20 ;;
  images|rootdir) row local-lvm 30; row nas 500; row tank 900 ;;
  local) row local 20 ;; local-lvm) row local-lvm 30 ;; nas) row nas 500 ;; tank) row tank 900 ;;
esac
`)
	f.release(f.s, false)
	return f.run(t, script, append([]string{"--dry-run"}, args...)...)
}

// What the scripts create when nobody chose: sizes that suit the node, on a
// storage with room. A chosen size the node doesn't have is refused for a VM
// before anything exists, because Proxmox won't start it.
func TestProxmoxVMFitsTheNode(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name, cores, memory string
		args                []string
		want                string
		fails               bool
	}{
		{"a small node gives the cores it has", "2", "32000", nil, "--cores 2 ", false},
		{"a big node gives four", "16", "32000", nil, "--cores 4 ", false},
		{"more cores than the node has", "2", "32000", []string{"--cores", "4"}, "this node has 2 cores", true},
		{"a small node gives half its memory", "4", "7800", nil, "--memory 3584 ", false},
		{"a 16 GB node gives eight", "4", "15800", nil, "--memory 8192 ", false},
		{"more memory than the node has", "4", "7800", []string{"--ram", "8192"}, "this node has 7800 MB", true},
		{"the usual storage is too full", "4", "32000", nil, "--scsi0 tank:0,", false},
		{"the usual storage has room", "4", "32000", []string{"--disk", "20"}, "--scsi0 local-lvm:0,", false},
		{"a chosen storage is kept", "4", "32000", []string{"--storage", "nas"}, "--scsi0 nas:0,", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, err := fitToNode(t, "proxmox-vm.sh", c.cores, c.memory, c.args...)
			if (err != nil) != c.fails || !strings.Contains(out, c.want) {
				t.Errorf("want %q (failing: %v), got err %v:\n%s", c.want, c.fails, err, out)
			}
		})
	}
}

// A container gets the same defaults, but shares the node's cores and memory:
// Proxmox runs one given more than there is, so that is a warning and the
// chosen size is kept.
func TestProxmoxLXCFitsTheNode(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name, cores, memory string
		args                []string
		want                []string
		fails               bool
	}{
		{"a small node gives the cores it has", "2", "32000", nil, []string{"--cores 2 "}, false},
		{"a big node gives four", "16", "32000", nil, []string{"--cores 4 "}, false},
		{"more cores than the node has", "2", "32000", []string{"--cores", "4"}, []string{"this node has 2 cores", "--cores 4 "}, false},
		{"no cores", "4", "32000", []string{"--cores", "0"}, []string{"cores must be"}, true},
		{"a small node gives half its memory", "4", "7800", nil, []string{"--memory 3584 "}, false},
		{"a 16 GB node gives eight", "4", "15800", nil, []string{"--memory 8192 "}, false},
		{"more memory than the node has", "4", "7800", []string{"--ram", "8192"}, []string{"this node has 7800 MB", "--memory 8192 "}, false},
		{"the usual storage is too full", "4", "32000", nil, []string{"--rootfs tank:64 ", " local:vztmpl/"}, false},
		{"the usual storage has room", "4", "32000", []string{"--disk", "20"}, []string{"--rootfs local-lvm:20 "}, false},
		{"a chosen storage is kept", "4", "32000", []string{"--storage", "nas"}, []string{"--rootfs nas:64 "}, false},
		{"a chosen storage without room", "4", "32000", []string{"--storage", "local-lvm"}, []string{"local-lvm has 30 GB free", "--rootfs local-lvm:64 "}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, err := fitToNode(t, "proxmox-lxc.sh", c.cores, c.memory, c.args...)
			if (err != nil) != c.fails {
				t.Errorf("failing: want %v, got err %v:\n%s", c.fails, err, out)
			}
			for _, want := range c.want {
				if !strings.Contains(out, want) {
					t.Errorf("want %q in:\n%s", want, out)
				}
			}
		})
	}
}
