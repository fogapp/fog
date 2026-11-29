package selfupdate

import (
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// stagingRE names what is staged beside fogd while a new binary comes
// down: swap's .fogd-new-<digits> (os.CreateTemp) and the compressed
// download beside it, .fogd-new-<digits>.zst (fetchArtifact), and install.sh's
// .fogd.XXXXXX and .fogd-rollback.XXXXXX (mktemp). Each is removed by the
// writer when it finishes or fails — but not when the process dies first,
// and a whole fogd left that way was never cleaned up.
var stagingRE = regexp.MustCompile(`^\.fogd(-new-[0-9]+(\.zst)?|\.[A-Za-z0-9]{6}|-rollback\.[A-Za-z0-9]{6})$`)

// stagingMaxAge is how old a staged file must be to count as abandoned: one
// still being written keeps a fresh mtime, and install.sh may be partway
// through a download beside a fogd that restarts.
const stagingMaxAge = time.Hour

// sweepStaging removes abandoned staged binaries from dir, fogd's own
// directory.
func sweepStaging(dir string, now time.Time) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range ents {
		if !e.Type().IsRegular() || !stagingRE.MatchString(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil || now.Sub(info.ModTime()) < stagingMaxAge {
			continue
		}
		p := filepath.Join(dir, e.Name())
		if err := os.Remove(p); err == nil {
			slog.Default().With("component", "selfupdate").Info("removed an abandoned update download", "path", p, "bytes", info.Size())
		}
	}
}
