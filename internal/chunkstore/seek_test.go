package chunkstore

import (
	"bytes"
	"io"
	"math/rand"
	"testing"
)

// A file read through OpenSeeker gives the same bytes as the file, from
// any offset and across chunk boundaries: what a byte-range request for a
// part of a large file relies on.
func TestOpenSeekerReadsAnyRange(t *testing.T) {
	s := newEnv(t).open()
	want := make([]byte, 300<<10) // many chunks at the test's small sizes
	rand.New(rand.NewSource(1)).Read(want)
	snap := snapshot(t, s, "app/hub", "s1", map[string][]byte{"d/big.bin": want, "d/empty": nil})
	e, err := s.Find(snap, "d/big.bin")
	if err != nil {
		t.Fatal(err)
	}
	if len(e.Chunks) < 3 {
		t.Fatalf("the test file is %d chunks; it needs several", len(e.Chunks))
	}
	r, err := s.OpenSeeker(e)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	if end, err := r.Seek(0, io.SeekEnd); err != nil || end != int64(len(want)) {
		t.Fatalf("size by seeking to the end: %d %v", end, err)
	}
	rng := rand.New(rand.NewSource(2))
	for range 50 {
		off := rng.Intn(len(want))
		n := 1 + rng.Intn(40<<10)
		if _, err := r.Seek(int64(off), io.SeekStart); err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(io.LimitReader(r, int64(n)))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want[off:min(off+n, len(want))]) {
			t.Fatalf("range %d+%d differs from the file", off, n)
		}
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if all, err := io.ReadAll(r); err != nil || !bytes.Equal(all, want) {
		t.Fatalf("read whole: %d bytes, %v", len(all), err)
	}

	// An entry whose recorded size is not what its chunks hold is refused
	// at open, since no whole-file digest will be checked later.
	bad := e
	bad.Size++
	if _, err := s.OpenSeeker(bad); err == nil {
		t.Fatal("an entry of the wrong size opened")
	}
	empty, err := s.Find(snap, "d/empty")
	if err != nil {
		t.Fatal(err)
	}
	er, err := s.OpenSeeker(empty)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := io.ReadAll(er); err != nil || len(b) != 0 {
		t.Fatalf("empty file: %d bytes, %v", len(b), err)
	}
}
