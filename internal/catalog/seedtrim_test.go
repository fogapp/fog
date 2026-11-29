package catalog

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTrimSeedKeepsTheLeadScreenshot(t *testing.T) {
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(filepath.Join("testdata", "catalogs", "fog-apps"))); err != nil {
		t.Fatal(err)
	}
	app := filepath.Join(dir, "apps", "fin")
	f, err := os.OpenFile(filepath.Join(app, "app.yaml"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString("screenshots:\n  - src: shot-1.webp\n    alt: The ledger\n  - src: shot-2.webp\n    alt: Budgets\n  - src: tile.svg\n    alt: The logo again\n")
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"shot-1.webp", "shot-2.webp"} {
		if err := os.WriteFile(filepath.Join(app, name), []byte("RIFF"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if err := TrimSeed(dir, "fog-apps"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(app, "shot-1.webp")); err != nil {
		t.Errorf("the lead screenshot was removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(app, "shot-2.webp")); !os.IsNotExist(err) {
		t.Errorf("shot-2.webp should be gone, stat says %v", err)
	}
	if _, err := os.Stat(filepath.Join(app, "tile.svg")); err != nil {
		t.Errorf("a screenshot that is also the logo was removed: %v", err)
	}

	// Read as a seed, fin lists what is there; read strictly, as a fetched
	// catalog is, the missing file is still a problem.
	seed, err := loadSeed(os.DirFS(dir), "fog-apps")
	if err != nil {
		t.Fatal(err)
	}
	var fin *Entry
	for i := range seed.Entries {
		if seed.Entries[i].ID == "fin" {
			fin = &seed.Entries[i]
		}
	}
	if fin == nil || len(seed.Problems) > 0 {
		t.Fatalf("seed read: fin=%v problems=%v", fin != nil, seed.Problems)
	}
	if len(fin.Screenshots) != 2 || filepath.Base(fin.Screenshots[0].Src) != "shot-1.webp" || filepath.Base(fin.Screenshots[1].Src) != "tile.svg" {
		t.Errorf("seed screenshots = %+v", fin.Screenshots)
	}
	strict, err := Load(os.DirFS(dir), "fog-apps")
	if err != nil {
		t.Fatal(err)
	}
	if len(strict.Problems) != 1 || strict.Problems[0].App != "fin" {
		t.Errorf("a strict read should flag fin's missing screenshot, got %+v", strict.Problems)
	}
}

func TestSeedStillNeedsTheLeadScreenshot(t *testing.T) {
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(filepath.Join("testdata", "catalogs", "fog-apps"))); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(dir, "apps", "fin", "app.yaml"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString("screenshots:\n  - src: shot-1.webp\n    alt: The ledger\n")
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	seed, err := loadSeed(os.DirFS(dir), "fog-apps")
	if err != nil {
		t.Fatal(err)
	}
	if len(seed.Problems) != 1 || seed.Problems[0].App != "fin" {
		t.Errorf("a missing lead screenshot should be a problem even in the seed, got %+v", seed.Problems)
	}
}
