package issues

import (
	"context"
	"path/filepath"
	"testing"

	"gitea.lan/matthew/fog/internal/homedns"
	"gitea.lan/matthew/fog/internal/store/storetest"
)

// A domain with nothing at home answering its names is worth saying once;
// fog's own DNS server, switched on, is the answer.
func TestNamesNeedInternet(t *testing.T) {
	st, err := storetest.Open(filepath.Join(t.TempDir(), "fog.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	sc := &Scanner{Store: st}
	if rep := sc.checkNamesNeedInternet(context.Background(), &snapshot{}); len(rep.findings) != 0 {
		t.Fatalf("no domain, yet: %+v", rep.findings)
	}
	sn := &snapshot{baseDomain: "home.example"}
	rep := sc.checkNamesNeedInternet(context.Background(), sn)
	if len(rep.findings) != 1 || rep.findings[0].Severity != "info" || rep.findings[0].FixURL != "/settings/network/dns" {
		t.Fatalf("a domain and no home DNS: %+v", rep.findings)
	}
	cfg := homedns.Default()
	cfg.Enabled = true
	if _, err := homedns.Save(st, cfg); err != nil {
		t.Fatal(err)
	}
	if rep := sc.checkNamesNeedInternet(context.Background(), sn); len(rep.findings) != 0 || len(rep.evaluated) != 1 {
		t.Fatalf("with fog's DNS on: %+v", rep)
	}
}
