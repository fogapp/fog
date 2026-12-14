package passphrase

import (
	"regexp"
	"testing"

	"gitea.lan/matthew/fog/internal/backup"
)

func TestNew(t *testing.T) {
	if len(words) < 7700 {
		t.Fatalf("the word list has %d words: too few to be picking from", len(words))
	}
	shape := regexp.MustCompile(`^[a-z]+-[a-z]+-[a-z]+-[a-z]+$`)
	seen := map[string]bool{}
	for range 2000 {
		p := New()
		if !shape.MatchString(p) {
			t.Fatalf("%q isn't four words", p)
		}
		// What fog makes up, fog must take.
		if err := backup.CheckKitPassphrase(p); err != nil {
			t.Fatalf("%q: %v", p, err)
		}
		seen[p] = true
	}
	if len(seen) != 2000 {
		t.Errorf("2000 draws gave %d passphrases", len(seen))
	}
}
