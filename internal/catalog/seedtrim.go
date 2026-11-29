package catalog

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// artworkPresent says whether a listing's artwork file is in its folder. A
// name that isn't a plain file name counts as present, so the strict check
// that follows reports it instead of it quietly going missing.
func artworkPresent(fsys fs.FS, id, file string) bool {
	if file == "" || strings.ContainsAny(file, `/\`) || strings.HasPrefix(file, ".") {
		return true
	}
	_, err := fs.Stat(fsys, "apps/"+id+"/"+file)
	return err == nil
}

// TrimSeed removes every screenshot but each listing's first from a
// catalog seed directory (internal/catalog/seed/<name>), so the binary
// carries what a store card shows and not the whole gallery. A fog that has
// never reached the network still shows every app with its lead picture;
// once it fetches the catalog, the rest come from that copy on its own
// disk, so no page ever loads artwork from the internet.
//
// It reads the catalog strictly first, so a broken catalog stops the seed
// rather than being trimmed into one that hides the problem, and reads it
// back the way a fog reads its seed afterwards: the trimmed copy must list
// exactly the same apps.
func TrimSeed(dir, name string) error {
	before, err := Load(os.DirFS(dir), name)
	if err != nil {
		return err
	}
	if len(before.Problems) > 0 {
		p := before.Problems[0]
		return fmt.Errorf("%s: %s: %s", name, p.App, p.Error)
	}
	keep := map[string]bool{}
	for _, e := range before.Entries {
		// Entries hold artwork as served URLs; the file is the last part.
		if e.Logo != "" {
			keep[e.ID+"/"+filepath.Base(e.Logo)] = true
		}
		if len(e.Screenshots) > 0 {
			keep[e.ID+"/"+filepath.Base(e.Screenshots[0].Src)] = true
		}
	}
	for _, e := range before.Entries {
		for _, s := range e.Screenshots[min(1, len(e.Screenshots)):] {
			file := filepath.Base(s.Src)
			if keep[e.ID+"/"+file] {
				continue
			}
			if err := os.Remove(filepath.Join(dir, "apps", e.ID, file)); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}
	after, err := loadSeed(os.DirFS(dir), name)
	if err != nil {
		return err
	}
	if len(after.Entries) != len(before.Entries) || len(after.Problems) > 0 {
		return fmt.Errorf("%s: the trimmed seed lists %d apps with %d problems; the catalog has %d", name, len(after.Entries), len(after.Problems), len(before.Entries))
	}
	return nil
}
