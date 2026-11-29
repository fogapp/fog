package pg

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

// upgradeCompleteFile is written into a cluster an upgrade set aside, once
// the upgrade has finished and verified the new cluster. Its content is the
// time it finished.
const upgradeCompleteFile = "fog-upgrade-complete"

func markUpgradeComplete(retired string, at time.Time) error {
	return os.WriteFile(filepath.Join(retired, upgradeCompleteFile), []byte(at.UTC().Format(time.RFC3339)+"\n"), 0o600)
}

// UpgradeCompletedAt reports when the upgrade that set the cluster at dir
// aside finished, and false when nothing says it did: an upgrade that was
// interrupted after the rename, or a failed attempt a rollback moved aside.
// Only a cluster with this record is safe to reclaim without the operator.
func UpgradeCompletedAt(dir string) (time.Time, bool) {
	raw, err := os.ReadFile(filepath.Join(dir, upgradeCompleteFile))
	if err != nil {
		return time.Time{}, false
	}
	at, err := time.Parse(time.RFC3339, strings.TrimSpace(string(raw)))
	if err != nil {
		return time.Time{}, false
	}
	return at, true
}
