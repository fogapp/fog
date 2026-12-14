package offsite

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"gitea.lan/matthew/fog/internal/backup"
	"gitea.lan/matthew/fog/internal/fsx"
	"gitea.lan/matthew/fog/internal/objstore"
)

// Reader is the read side of a locker: what the restore doors, the CLI
// and the verifier share. It needs a bucket client, a layout, and an
// opened key ring — no fog database, no local state.
type Reader struct {
	Client *objstore.Client
	Layout Layout
	Keys   *Keyring
	// LatestIndex is the index key this fog last wrote, when it is the
	// fog reading (Manager.Reader): tried first, so a bucket writer who
	// deletes or spoils it is noticed (IndexInfo.FellBack) rather than
	// quietly served an older one. Empty on a fresh machine.
	LatestIndex string
}

// maxDocument bounds the plaintext of the sealed JSON documents (rows,
// manifests, index) a reader will read; they are decoded as they stream,
// not held whole. A Files manifest of a million files is ~200 MB;
// anything past this is not a document, it is a mistake.
const maxDocument = 512 << 20

// Discover lists the locker ids under a prefix.
func Discover(ctx context.Context, c *objstore.Client, prefix string) ([]string, error) {
	ids, err := c.ListPrefixes(ctx, LockersRoot(prefix))
	// The probe's scratch space sits beside the lockers; a test object
	// the key could not hide must not pass for one.
	return slices.DeleteFunc(ids, func(id string) bool { return id == "probe" }), err
}

// FetchLocker reads and parses locker.json.
func FetchLocker(ctx context.Context, c *objstore.Client, l Layout) (*Locker, error) {
	data, _, err := c.GetBytes(ctx, l.LockerJSON(), 1<<20)
	if err != nil {
		if errors.Is(err, objstore.ErrNotFound) {
			return nil, fmt.Errorf("no locker at %s: %w", l.Root(), err)
		}
		return nil, err
	}
	lk, err := ParseLocker(data)
	if err != nil {
		return nil, err
	}
	if lk.ID != l.ID {
		return nil, fmt.Errorf("locker.json at %s claims id %s", l.Root(), lk.ID)
	}
	return lk, nil
}

// Kits lists the recovery kits in the locker, newest first.
func (r *Reader) Kits(ctx context.Context) ([]IndexKit, error) {
	var kits []IndexKit
	err := r.Client.List(ctx, r.Layout.KitsPrefix(), func(o objstore.Object) error {
		name := strings.TrimPrefix(o.Key, r.Layout.KitsPrefix())
		// Only well-formed kit names. A planted "zzzz.enc" would otherwise
		// sort newest and replay; it is ignored, never trusted.
		if !backup.KitObjectName(name) {
			return nil
		}
		kits = append(kits, IndexKit{Name: name, Bytes: o.Size, Stamp: StampOf(name), Received: o.LastModified})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(kits, func(i, j int) bool { return kits[i].Name > kits[j].Name })
	return kits, nil
}

// MaxKitBytes caps a recovery kit read from the bucket (backup.MaxKitBytes:
// sized from measured kits). A var so tests can shrink it.
var MaxKitBytes int64 = backup.MaxKitBytes

// kitReadStall and kitFetchCap bound one kit download; vars for tests.
var (
	kitReadStall = 30 * time.Second
	kitFetchCap  = 10 * time.Minute
)

type progressReader struct {
	r io.Reader
	n *atomic.Int64
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.n.Add(int64(n))
	return n, err
}

// FetchKit copies a kit's sealed bytes — the same .enc the box wrote — to
// dst, up to MaxKitBytes. Kits are not locker-sealed; DecryptKit opens them.
func (r *Reader) FetchKit(ctx context.Context, name string, dst io.Writer) (int64, error) {
	// Bounded in time as well as size: a bucket that trickles a kit must
	// not hold whoever is waiting on it. No byte for kitReadStall, or the
	// whole read past kitFetchCap, and it is given up.
	ctx, cancel := context.WithTimeout(ctx, kitFetchCap)
	defer cancel()
	rc, _, err := r.Client.Get(ctx, r.Layout.Kit(name), "")
	if err != nil {
		return 0, err
	}
	defer rc.Close()
	var got atomic.Int64
	// Read once here, not in the watchdog: the watchdog is not joined, so
	// it may still be running when a test puts kitReadStall back.
	stall := kitReadStall
	go func() {
		last, since := int64(-1), time.Now()
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(stall / 4):
			}
			if n := got.Load(); n != last {
				last, since = n, time.Now()
			} else if time.Since(since) >= stall {
				cancel()
				return
			}
		}
	}()
	n, err := io.Copy(dst, &progressReader{r: io.LimitReader(rc, MaxKitBytes+1), n: &got})
	if err != nil {
		return n, err
	}
	if n > MaxKitBytes {
		return n, fmt.Errorf("recovery kit %q is larger than the %d-byte cap — refusing it", name, MaxKitBytes)
	}
	return n, nil
}

// Index reads the newest valid index document (IndexInfo, without the
// account of how it was chosen).
func (r *Reader) Index(ctx context.Context) (*Index, error) {
	ix, _, err := r.IndexInfo(ctx)
	return ix, err
}

// maxIndexTries bounds how many index documents IndexInfo opens: the sync
// keeps the newest few (indexKeep), so a reader never needs more, and a
// bucket writer cannot make every reader download and try a thousand.
const maxIndexTries = 6

// maxIndexDocument bounds one index document. An index lists app rows
// without their manifests and one line per Files snapshot — kilobytes for
// a busy fleet; this is room for tens of thousands of rows.
const maxIndexDocument = 32 << 20

// minSealedDocument is smaller than any sealed document: header, nonce and
// tag alone outweigh it.
const minSealedDocument = 32

// IndexChoice says which index IndexInfo chose and what it passed over.
type IndexChoice struct {
	Key string `json:"key"`
	// Newest is the newest well-formed index name the bucket lists.
	Newest string `json:"newest"`
	// FellBack is set when the chosen index is not the newest listed, or
	// not the one this fog recorded writing last: a newer one would not
	// open, or the recorded one is gone. What the reader shows may be out
	// of date, and someone may have tampered with the bucket.
	FellBack bool     `json:"fellBack"`
	Skipped  []string `json:"skipped,omitempty"`
}

// IndexInfo reads the newest index that opens, parses and names this
// locker. The index this fog recorded writing last (LatestIndex) is a
// floor, not a ceiling: a newer valid one is preferred (a machine restored
// from a kit carries the record of the night before the kit, and the night
// after it is newer), the recorded one is always tried whatever junk was
// planted ahead of it, and choosing anything older than it is a fall-back.
// A planted junk object ("index/zzzz", or one that will not open) must not
// break recovery, the setup preview or `fog-locker ls`: an object too small
// or too large is passed over unread, at most maxIndexTries are opened
// besides the recorded one, and the choice says whether it fell back.
// ErrNoIndex when none is usable.
func (r *Reader) IndexInfo(ctx context.Context) (*Index, IndexChoice, error) {
	var keys []string
	sizes := map[string]int64{}
	err := r.Client.List(ctx, r.Layout.IndexPrefix(), func(o objstore.Object) error {
		name := strings.TrimPrefix(o.Key, r.Layout.IndexPrefix())
		if StampOf(name) != "" && strings.HasSuffix(name, ".json") {
			keys = append(keys, o.Key)
			sizes[o.Key] = o.Size
		}
		return nil
	})
	if err != nil {
		return nil, IndexChoice{}, err
	}
	sort.Sort(sort.Reverse(sort.StringSlice(keys)))
	var choice IndexChoice
	if len(keys) > 0 {
		choice.Newest = keys[0]
	}
	tries := 0
	for _, k := range keys {
		recorded := k == r.LatestIndex
		// An object too small to be sealed, or larger than any index, is
		// passed over without a download; only real attempts count, and
		// the recorded index is always attempted.
		if sizes[k] < minSealedDocument || sizes[k] > maxIndexDocument {
			choice.Skipped = append(choice.Skipped, k)
			continue
		}
		if !recorded {
			if tries >= maxIndexTries {
				if r.LatestIndex != "" && k > r.LatestIndex {
					continue // still reach the recorded one
				}
				break
			}
			tries++
		}
		var ix Index
		if err := r.document(ctx, k, &ix, maxIndexDocument); err == nil && ix.Format == Format && (ix.LockerID == "" || ix.LockerID == r.Layout.ID) {
			choice.Key = k
			if r.LatestIndex != "" {
				choice.FellBack = k < r.LatestIndex
			} else {
				choice.FellBack = k != choice.Newest
			}
			return &ix, choice, nil
		}
		choice.Skipped = append(choice.Skipped, k)
		r.logSkip(k)
	}
	if r.LatestIndex != "" {
		choice.FellBack = true
	}
	return nil, choice, ErrNoIndex
}

// logSkip is overridable in tests; by default it is quiet (a skipped index is
// expected noise during a tamper, caught by the locker re-check).
var logSkip = func(string) {}

func (r *Reader) logSkip(key string) { logSkip(key) }

var ErrNoIndex = errors.New("the locker has no index yet")

// Document opens a sealed JSON object into v.
func (r *Reader) Document(ctx context.Context, key string, v any) error {
	return r.document(ctx, key, v, maxDocument)
}

// document is Document reading at most limit bytes of plaintext.
func (r *Reader) document(ctx context.Context, key string, v any, limit int64) error {
	return r.decodeDocument(ctx, key, limit, func(src io.Reader) error {
		dec := json.NewDecoder(src)
		if err := dec.Decode(v); err != nil {
			return err
		}
		return endOfDocument(dec)
	})
}

// filesSnapshot reads a Files manifest into snap, every field but its file
// list; each file is handed to each in order (nil passes over them) and
// never collected here. A manifest of a million files is ~200 MB of JSON:
// it is decoded as it streams out of the bucket, a file at a time, so a
// caller that only wants its totals holds none of it, and one that wants
// the list holds the entries alone — never the sealed or plain document.
func (r *Reader) filesSnapshot(ctx context.Context, stamp string, snap *FilesSnapshot, each func(FileEntry)) error {
	return r.decodeDocument(ctx, r.Layout.FilesSnapshot(stamp), maxDocument, func(src io.Reader) error {
		return decodeFilesSnapshot(src, snap, each)
	})
}

// decodeDocument streams a sealed object's plaintext, at most limit bytes,
// to decode. Every frame authenticates before decode sees its bytes, and
// decode must read to the end (endOfDocument), so a truncated object
// fails rather than parsing as far as it goes.
func (r *Reader) decodeDocument(ctx context.Context, key string, limit int64, decode func(io.Reader) error) error {
	src, err := r.Open(ctx, key)
	if err != nil {
		return err
	}
	defer src.Close()
	capped := &capReader{r: src, left: limit, limit: limit}
	if err := decode(capped); err != nil {
		if capped.err != nil {
			return fmt.Errorf("%s: %w", key, capped.err)
		}
		return fmt.Errorf("%s: not valid JSON: %w", key, err)
	}
	return nil
}

// endOfDocument insists nothing but whitespace follows the value just
// decoded, reading to the end of the stream — which is what authenticates
// a sealed object's final frame.
func endOfDocument(dec *json.Decoder) error {
	if _, err := dec.Token(); err != io.EOF {
		if err == nil {
			err = errors.New("data after the document")
		}
		return err
	}
	return nil
}

// capReader passes at most limit bytes and remembers why it failed — a
// read error from below (a frame that will not open) or the cap — so the
// decoder's error can be told apart from the stream's.
type capReader struct {
	r           io.Reader
	left, limit int64
	err         error
}

func (c *capReader) Read(p []byte) (int, error) {
	if c.err != nil {
		return 0, c.err
	}
	// Up to one byte past the cap: it tells a document that ends exactly
	// on the cap from one that goes on.
	if int64(len(p)) > c.left+1 {
		p = p[:c.left+1]
	}
	n, err := c.r.Read(p)
	if c.left -= int64(n); c.left < 0 {
		c.err = fmt.Errorf("plaintext exceeds %d bytes", c.limit)
		return 0, c.err
	}
	if err != nil && err != io.EOF {
		c.err = err
	}
	return n, err
}

// decodeFilesSnapshot is filesSnapshot's decoder: the manifest object a
// token at a time, its "files" array an entry at a time, every other field
// decoded as encoding/json would decode the whole document.
func decodeFilesSnapshot(src io.Reader, snap *FilesSnapshot, each func(FileEntry)) error {
	dec := json.NewDecoder(src)
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if tok == nil {
		return endOfDocument(dec) // null leaves snap as it is
	}
	if tok != json.Delim('{') {
		return fmt.Errorf("a Files manifest is an object, not %v", tok)
	}
	rest := map[string]json.RawMessage{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		name, _ := tok.(string)
		if !strings.EqualFold(name, "files") {
			var raw json.RawMessage
			if err := dec.Decode(&raw); err != nil {
				return err
			}
			rest[name] = raw
			continue
		}
		if tok, err = dec.Token(); err != nil {
			return err
		}
		if tok == nil {
			continue
		}
		if tok != json.Delim('[') {
			return fmt.Errorf(`a Files manifest's "files" is a list, not %v`, tok)
		}
		for dec.More() {
			var f FileEntry
			if err := dec.Decode(&f); err != nil {
				return err
			}
			if each != nil {
				each(f)
			}
		}
		if _, err := dec.Token(); err != nil { // ]
			return err
		}
	}
	if _, err := dec.Token(); err != nil { // }
		return err
	}
	if err := endOfDocument(dec); err != nil {
		return err
	}
	// The rest is the manifest's header: a few fields, decoded as a whole.
	head, err := json.Marshal(rest)
	if err != nil {
		return err
	}
	return json.Unmarshal(head, snap)
}

// bytes is a small sealed object's plaintext, at most limit bytes.
func (r *Reader) bytes(ctx context.Context, key string, limit int64) ([]byte, error) {
	sealed, _, err := r.Client.GetBytes(ctx, key, limit)
	if err != nil {
		return nil, err
	}
	plain, err := r.Keys.OpenBytes(r.Layout.Name(key), sealed, limit)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", key, err)
	}
	return plain, nil
}

// Open streams a sealed object's plaintext. The caller closes it; the
// final read reports ErrTruncated or ErrBadKey if the object is not whole.
func (r *Reader) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	rc, _, err := r.Client.Get(ctx, key, "")
	if err != nil {
		return nil, err
	}
	pr, err := r.Keys.Open(rc, r.Layout.Name(key))
	if err != nil {
		rc.Close()
		return nil, fmt.Errorf("%s: %w", key, err)
	}
	return &readCloser{Reader: pr, closer: rc}, nil
}

type readCloser struct {
	io.Reader
	closer io.Closer
}

func (rc *readCloser) Close() error { return rc.closer.Close() }

// FetchTo opens a sealed object into a file, hashing the plaintext as it
// lands. Written to a sibling temp file and renamed only after the last
// frame authenticated, so a partial download never sits where a whole
// one is expected.
func (r *Reader) FetchTo(ctx context.Context, key, dst string) (sha256hex string, n int64, err error) {
	src, err := r.Open(ctx, key)
	if err != nil {
		return "", 0, err
	}
	defer src.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return "", 0, err
	}
	h := sha256.New()
	err = fsx.WriteAtomic(dst, 0o600, func(w io.Writer) error {
		var cerr error
		if n, cerr = io.Copy(io.MultiWriter(w, h), src); cerr != nil {
			return fmt.Errorf("fetching %s: %w", key, cerr)
		}
		return nil
	})
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// Hash reads a sealed object end to end — every frame authenticating —
// and returns its plaintext's digest and length, without keeping a byte.
func (r *Reader) Hash(ctx context.Context, key string) (sha256hex string, n int64, err error) {
	src, err := r.Open(ctx, key)
	if err != nil {
		return "", 0, err
	}
	defer src.Close()
	h := sha256.New()
	if n, err = io.Copy(h, src); err != nil {
		return "", 0, fmt.Errorf("fetching %s: %w", key, err)
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// AppRows lists an app's sealed rows in the locker, newest first, by
// listing (not the index) — the truth, for callers that need it.
func (r *Reader) AppRows(ctx context.Context, app string) ([]AppRow, error) {
	var keys []string
	err := r.Client.List(ctx, r.Layout.AppPrefix(app), func(o objstore.Object) error {
		if strings.HasSuffix(o.Key, ".json") {
			keys = append(keys, o.Key)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Sort(sort.Reverse(sort.StringSlice(keys)))
	rows := make([]AppRow, 0, len(keys))
	for _, k := range keys {
		var row AppRow
		if err := r.Document(ctx, k, &row); err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// Bounds on IndexFromListing: rows read per app and in all, the size of
// one row document (a row with its manifest; a big Files-free app's is
// kilobytes), and the bytes read in all.
const (
	listingRowsPerApp = 60
	listingRowsTotal  = 2000
	maxRowDocument    = 8 << 20
	listingBudget     = 256 << 20
)

// IndexFromListing builds what an index would say from the bucket's
// listing and the sealed rows themselves: the fallback when no index is
// readable. A row that will not open is left out, not fatal; Files
// snapshots carry their stamps alone.
func (r *Reader) IndexFromListing(ctx context.Context) (*Index, error) {
	ix := &Index{Format: Format, LockerID: r.Layout.ID, Apps: map[string][]AppRow{}, Files: []IndexFiles{}}
	apps, err := r.Apps(ctx)
	if err != nil {
		return nil, err
	}
	// Bounded: a bucket writer can list as many objects as it likes. Only
	// the newest rows per app are read, each held to a row's size, and the
	// whole read to a budget.
	read, budget := 0, int64(listingBudget)
	for _, app := range apps {
		var keys []string
		sizes := map[string]int64{}
		if err := r.Client.List(ctx, r.Layout.AppPrefix(app), func(o objstore.Object) error {
			if strings.HasSuffix(o.Key, ".json") && StampOf(o.Key) != "" {
				keys = append(keys, o.Key)
				sizes[o.Key] = o.Size
			}
			return nil
		}); err != nil {
			return nil, err
		}
		sort.Sort(sort.Reverse(sort.StringSlice(keys)))
		perApp := 0
		for _, k := range keys {
			if perApp >= listingRowsPerApp || read >= listingRowsTotal || sizes[k] > maxRowDocument || sizes[k] > budget {
				continue
			}
			read++
			perApp++
			budget -= sizes[k]
			var row AppRow
			if r.document(ctx, k, &row, maxRowDocument) == nil && row.App == app && row.Stamp != "" {
				ix.Apps[app] = append(ix.Apps[app], row)
			}
		}
		sort.Slice(ix.Apps[app], func(i, j int) bool { return ix.Apps[app][i].Stamp > ix.Apps[app][j].Stamp })
	}
	stamps, err := r.FilesSnapshots(ctx)
	if err != nil {
		return nil, err
	}
	for _, st := range stamps {
		ix.Files = append(ix.Files, IndexFiles{Stamp: st})
	}
	ix.Kits, _ = r.Kits(ctx)
	return ix, nil
}

// Apps lists the app names present in the locker.
func (r *Reader) Apps(ctx context.Context) ([]string, error) {
	return r.Client.ListPrefixes(ctx, r.Layout.AppsPrefix())
}

// FilesSnapshots lists the Files snapshot stamps in the locker, newest
// first.
func (r *Reader) FilesSnapshots(ctx context.Context) ([]string, error) {
	var stamps []string
	err := r.Client.List(ctx, r.Layout.FilesSnapshotsPrefix(), func(o objstore.Object) error {
		if s := StampOf(o.Key); s != "" {
			stamps = append(stamps, s)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Sort(sort.Reverse(sort.StringSlice(stamps)))
	return stamps, nil
}
