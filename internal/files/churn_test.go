package files

import (
	"context"
	"testing"
	"time"

	"gitea.lan/matthew/fog/internal/jobs"
)

func TestChurnFolder(t *testing.T) {
	for rel, want := range map[string]string{
		"Apps/Stream/cache/a/b.jpg": "Apps/Stream/cache",
		"Apps/Stream/cache/b.jpg":   "Apps/Stream/cache",
		"Apps/Stream/notes.txt":     "Apps/Stream",
		"Content/Movies/x/film.mkv": "Content/Movies",
		"Content/Movies/film.mkv":   "Content/Movies",
		"Notes/a.txt":               "Notes",
		"top.txt":                   "top.txt",
	} {
		if got := churnFolder(rel); got != want {
			t.Errorf("churnFolder(%q) = %q, want %q", rel, got, want)
		}
	}
}

// Each Drive snapshot records what each folder added; a folder whose files
// didn't change adds nothing the second night, and the report over the
// window names the folder that keeps changing.
func TestDriveSnapshotChurn(t *testing.T) {
	t.Parallel()
	m, _, _ := storeManager(t)
	ctx := context.Background()
	write(t, m, "Apps/Stream/cache/thumb.jpg", bigContent(1, 200<<10))
	write(t, m, "Content/Movies/film.mkv", bigContent(2, 300<<10))
	if _, err := m.RunSnapshot(ctx, jobs.NewProgress()); err != nil {
		t.Fatal(err)
	}
	// Night two: the cache is rewritten, the film is not.
	time.Sleep(10 * time.Millisecond)
	write(t, m, "Apps/Stream/cache/thumb.jpg", bigContent(3, 200<<10))
	if _, err := m.RunSnapshot(ctx, jobs.NewProgress()); err != nil {
		t.Fatal(err)
	}
	got, err := m.Store.ChurnSince(time.Now().Add(-time.Hour).UTC().Format(time.RFC3339))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name != "Apps/Stream/cache" || got[0].Nights != 2 || got[0].Bytes < 350<<10 {
		t.Fatalf("churn = %+v", got)
	}
	if got[1].Name != "Content/Movies" || got[1].Nights != 1 {
		t.Errorf("movies = %+v", got[1])
	}
}
