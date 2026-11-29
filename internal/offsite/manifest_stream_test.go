package offsite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"gitea.lan/matthew/fog/internal/objstore"
)

// manifestCases are Files snapshots whose JSON the streaming writer and
// reader must agree with encoding/json on byte for byte: no files (a null
// list), awkward paths (quotes, the list's own key, HTML characters,
// non-ASCII), and the fields after the list.
func manifestCases() []FilesSnapshot {
	many := FilesSnapshot{Format: Format, Stamp: "20261110-011500", CreatedAt: "2026-11-10T01:15:00Z", Root: "/srv/files"}
	for i := range 2000 {
		many.Files = append(many.Files, FileEntry{Path: fmt.Sprintf("dir%d/file %d.txt", i%13, i), Size: int64(i) * 4099, Mtime: 1_700_000_000_000_000_000 + int64(i),
			SHA256: strings.Repeat("ab", 32), Blob: strings.Repeat("cd", 32)})
		many.Bytes += int64(i) * 4099
		many.Count++
	}
	return []FilesSnapshot{
		{Format: Format, Stamp: "20261110-011500", CreatedAt: "2026-11-10T01:15:00Z", Root: "/srv/files"},
		{Format: Format, Stamp: "20261110-011500", Root: `/srv/"files":[]`, Excluded: []string{"a", `"files":[]`}, SourceSnapshotID: 7,
			Files: []FileEntry{
				{Path: `odd "files":[] name.txt`, Size: 3, Mtime: 9, SHA256: strings.Repeat("0", 64), Blob: strings.Repeat("1", 64)},
				{Path: "<b>&amp;</b> café ☃ .txt", Size: 0, SHA256: strings.Repeat("2", 64), Blob: strings.Repeat("3", 64)},
			}, Bytes: 3, Count: 2},
		many,
	}
}

// The manifest written a file at a time is the bytes json.Marshal makes
// of the whole snapshot, and the streaming reader gives back the snapshot
// json.Unmarshal would — so lockers written before and after read alike.
func TestFilesManifestStreamsByteForByte(t *testing.T) {
	for i, want := range manifestCases() {
		whole, err := json.Marshal(want)
		if err != nil {
			t.Fatal(err)
		}
		head := want
		head.Files, head.Bytes, head.Count = nil, 0, 0
		doc, err := newFilesDoc(&head, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range want.Files {
			if err := doc.add(f); err != nil {
				t.Fatal(err)
			}
		}
		head.Bytes, head.Count = want.Bytes, want.Count
		got, err := doc.finish(&head)
		if err != nil {
			t.Fatal(err)
		}
		if got != string(whole) {
			t.Fatalf("case %d: streamed manifest differs from json.Marshal:\n got %.300s\nwant %.300s", i, got, whole)
		}

		var viaUnmarshal FilesSnapshot
		if err := json.Unmarshal(whole, &viaUnmarshal); err != nil {
			t.Fatal(err)
		}
		var streamed FilesSnapshot
		var files []FileEntry
		if err := decodeFilesSnapshot(bytes.NewReader(whole), &streamed, func(f FileEntry) { files = append(files, f) }); err != nil {
			t.Fatalf("case %d: %v", i, err)
		}
		if streamed.Files != nil {
			t.Fatalf("case %d: the header kept a file list", i)
		}
		streamed.Files = files
		if !reflect.DeepEqual(streamed, viaUnmarshal) {
			t.Fatalf("case %d: streamed decode differs:\n got %+v\nwant %+v", i, streamed, viaUnmarshal)
		}
	}
}

// The streaming decoder refuses what json.Unmarshal refuses: malformed
// JSON, a list that is not one, and anything after the document.
func TestFilesManifestDecodeRefusesJunk(t *testing.T) {
	for _, doc := range []string{``, `{`, `{"files":[{"path":1}]}`, `{"files":{}}`, `[]`, `{"stamp":"x"} {}`, `{"files":[]}x`} {
		var snap FilesSnapshot
		if err := decodeFilesSnapshot(strings.NewReader(doc), &snap, nil); err == nil {
			t.Fatalf("%q decoded", doc)
		}
	}
	var snap FilesSnapshot
	if err := decodeFilesSnapshot(strings.NewReader(" null \n"), &snap, nil); err != nil {
		t.Fatalf("null: %v", err)
	}
}

// A sealed document is decoded as it streams but still read to its end: a
// truncated one, one past the cap, or one with junk after the JSON fails,
// with the errors a whole read gave.
func TestDocumentStreamsWithinItsLimit(t *testing.T) {
	// Parts smaller than the manifest: it goes up in parts, never sealed
	// whole in memory.
	orig := PartSize
	PartSize = 128 << 10
	t.Cleanup(func() { PartSize = orig })
	r, client, fake := testBucket(t)
	ctx := context.Background()
	snap := manifestCases()[2]
	whole, _ := json.Marshal(snap)
	key := r.Layout.FilesSnapshot(snap.Stamp)
	up := &Uploader{Client: r.Client, Keys: r.Keys, Spool: t.TempDir()}
	n, err := up.putDocument(ctx, key, r.Layout.Name(key), string(whole))
	if err != nil {
		t.Fatal(err)
	}
	if n != SealedSize(int64(len(whole))) || fake.Calls("create-multipart") != 1 {
		t.Fatalf("sealed %d bytes for %d of plaintext, %d multipart uploads", n, len(whole), fake.Calls("create-multipart"))
	}
	var got FilesSnapshot
	if err := r.Document(ctx, key, &got); err != nil || !reflect.DeepEqual(got, snap) {
		t.Fatalf("Document: %v", err)
	}
	var head FilesSnapshot
	count := 0
	if err := r.filesSnapshot(ctx, snap.Stamp, &head, func(FileEntry) { count++ }); err != nil || count != len(snap.Files) || head.Count != snap.Count {
		t.Fatalf("filesSnapshot: %d files, %+v, %v", count, head.Count, err)
	}

	// Cut at the last frame: every frame but the final one opens, and the
	// read must still fail.
	sealed, _, err := client.GetBytes(ctx, key, 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.PutBytes(ctx, key, sealed[:len(sealed)-tagSize-1], objstore.PutOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := r.Document(ctx, key, &got); !errors.Is(err, ErrBadKey) && !errors.Is(err, ErrTruncated) {
		t.Fatalf("truncated: %v", err)
	}
	if err := r.filesSnapshot(ctx, snap.Stamp, &head, nil); !errors.Is(err, ErrBadKey) && !errors.Is(err, ErrTruncated) {
		t.Fatalf("truncated manifest: %v", err)
	}

	plant(t, r, key, whole)
	if err := r.document(ctx, key, &got, int64(len(whole))); err != nil {
		t.Fatalf("a document exactly at the cap: %v", err)
	}
	if err := r.document(ctx, key, &got, int64(len(whole))-1); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("over the cap: %v", err)
	}
	plant(t, r, key, append(whole, " {}"...))
	if err := r.Document(ctx, key, &got); err == nil || !strings.Contains(err.Error(), "not valid JSON") {
		t.Fatalf("junk after the document: %v", err)
	}
}
