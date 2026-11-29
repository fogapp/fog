package files

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"image"
	"image/jpeg"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// fakeFFmpeg puts a shell script where haveFFmpeg looks, for the test.
func fakeFFmpeg(t *testing.T, script string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ffmpeg")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	ffmpegMu.Lock()
	old := ffmpegPath
	ffmpegPath = path
	ffmpegMu.Unlock()
	t.Cleanup(func() {
		ffmpegMu.Lock()
		ffmpegPath = old
		ffmpegMu.Unlock()
	})
}

// bigJPEG is a 9-megapixel baseline JPEG, over thumbFFmpegPixels.
func bigJPEG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, 3000, 3000)), nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func readThumb(t *testing.T, m *Manager, rel string, w int) ([]byte, string) {
	t.Helper()
	f, etag, _, err := m.Thumbnail(context.Background(), rel, w)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return b, etag
}

// A big JPEG is ffmpeg's to render when the host has it: its pixels never
// enter fogd's heap. It is still cached under its digest.
func TestBigJPEGThumbnailGoesToFFmpeg(t *testing.T) {
	m := newManager(t)
	m.DataDir = t.TempDir()
	src := bigJPEG(t)
	write(t, m, "pics/big.jpg", string(src))
	fakeFFmpeg(t, "printf FROMFFMPEG")

	out, etag := readThumb(t, m, "pics/big.jpg", 320)
	if string(out) != "FROMFFMPEG" {
		t.Fatalf("thumbnail %q…: want ffmpeg's", out[:min(len(out), 16)])
	}
	if want := sha256.Sum256(src); etag != hex.EncodeToString(want[:]) {
		t.Fatalf("etag %s, want the file's digest", etag)
	}
}

// When ffmpeg can't render it, the decoder here still does.
func TestBigJPEGThumbnailFallsBackWhenFFmpegFails(t *testing.T) {
	m := newManager(t)
	m.DataDir = t.TempDir()
	src := bigJPEG(t)
	write(t, m, "pics/big.jpg", string(src))
	fakeFFmpeg(t, "exit 1")

	out, etag := readThumb(t, m, "pics/big.jpg", 96)
	img, err := jpeg.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Dx() != 96 {
		t.Fatalf("width %d, want 96", img.Bounds().Dx())
	}
	if want := sha256.Sum256(src); etag != hex.EncodeToString(want[:]) {
		t.Fatalf("etag %s, want the file's digest", etag)
	}
}

func TestJPEGBaseline(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, 8, 8)), nil)
	base := buf.Bytes()
	if !jpegBaseline(base) {
		t.Fatal("image/jpeg's output read as not baseline")
	}
	sof := bytes.Index(base, []byte{0xff, 0xc0})
	prog := bytes.Clone(base)
	prog[sof+1] = 0xc2
	if jpegBaseline(prog) {
		t.Fatal("SOF2 read as baseline")
	}
	// An APP1 segment carrying a baseline preview ahead of a progressive
	// frame: the walk skips the segment, a search for the marker wouldn't.
	app1 := append([]byte{0xff, 0xe1, 0, byte(2 + len(base))}, base...)
	withPreview := append(append([]byte{0xff, 0xd8}, app1...), prog[2:]...)
	if jpegBaseline(withPreview) {
		t.Fatal("the preview's frame was taken for the image's")
	}
	if jpegBaseline([]byte("not a jpeg")) || jpegBaseline(base[:sof]) {
		t.Fatal("an unreadable header read as baseline")
	}
}

// Serving a thumbnail marks it used, but not on every request.
func TestOpenThumbTouches(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "t.jpg")
	os.WriteFile(path, []byte("x"), 0o644)
	old := time.Now().Add(-48 * time.Hour)
	os.Chtimes(path, old, old)
	f, err := openThumb(path)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	fi, _ := os.Stat(path)
	if time.Since(fi.ModTime()) > time.Minute {
		t.Fatalf("mtime %v: not touched", fi.ModTime())
	}
	recent := time.Now().Add(-time.Hour)
	os.Chtimes(path, recent, recent)
	f, _ = openThumb(path)
	f.Close()
	if fi, _ := os.Stat(path); !fi.ModTime().Equal(recent) {
		t.Fatal("a recently used thumbnail was touched again")
	}
}

// Over budget, the least recently used go first, down to nine tenths.
func TestEvictThumbsLeastRecentlyUsed(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	now := time.Now()
	var thumbs []cachedThumb
	for i := range 10 {
		p := filepath.Join(dir, string(rune('a'+i)))
		os.WriteFile(p, make([]byte, 100), 0o644)
		// a is the most recently used, j the least.
		thumbs = append(thumbs, cachedThumb{p, 100, now.Add(-time.Duration(i) * time.Hour)})
	}
	evictThumbs(thumbs, 1000) // at budget: nothing goes
	if ents, _ := os.ReadDir(dir); len(ents) != 10 {
		t.Fatalf("%d left at budget, want 10", len(ents))
	}
	evictThumbs(thumbs, 800) // to 720: three go
	ents, _ := os.ReadDir(dir)
	var left string
	for _, e := range ents {
		left += e.Name()
	}
	if left != "abcdefg" {
		t.Fatalf("left %q, want the seven most recently used", left)
	}
}

// The daily sweep applies the budget across the digest shards and by-stat.
func TestSweepThumbsEvictsOverBudget(t *testing.T) {
	m := newManager(t)
	m.DataDir = t.TempDir()
	content := "kept"
	write(t, m, "a.txt", content)
	sum := sha256.Sum256([]byte(content))
	sha := hex.EncodeToString(sum[:])
	if _, err := m.List("", ListOpts{}); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(filepath.Join(m.Root(), "a.txt"))
	ix, _ := m.Index()
	ix.SetHash("a.txt", info.Size(), info.ModTime().UnixNano(), sha)

	old := time.Now().Add(-time.Hour)
	for _, w := range thumbWidths {
		p := thumbPath(m.thumbsDir(), sha, w)
		writeThumb(p, make([]byte, 100))
		if w == 1024 {
			os.Chtimes(p, old, old)
		}
	}
	saved := thumbDiskBudget
	thumbDiskBudget = 250
	t.Cleanup(func() { thumbDiskBudget = saved })
	m.sweepThumbs()

	for _, w := range thumbWidths {
		_, err := os.Stat(thumbPath(m.thumbsDir(), sha, w))
		if gone := err != nil; gone != (w == 1024) {
			t.Errorf("width %d: gone=%v", w, gone)
		}
	}
}
