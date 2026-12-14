// Package passphrase makes up passphrases a person can read, copy onto
// paper and type back: a few words picked at random.
package passphrase

import (
	"crypto/rand"
	_ "embed"
	"math/big"
	"strings"
)

// words.txt is the EFF's long word list, made for passphrases (no word is
// the start of another, none is rude), without its four hyphenated words:
// https://www.eff.org/dice, CC BY 3.0 US.
//
//go:embed words.txt
var list string

var words = strings.Fields(list)

// Words is how many words New picks. Four are 51 bits: out of reach behind
// the slow key derivation a recovery kit and a locker are sealed with, the
// only way to test a guess.
const Words = 4

// New is a fresh passphrase, like "harbor-violet-cactus-lantern".
func New() string {
	out := make([]string, Words)
	for i := range out {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(words))))
		if err != nil {
			panic(err) // crypto/rand doesn't fail on the Go fog builds with
		}
		out[i] = words[n.Int64()]
	}
	return strings.Join(out, "-")
}
