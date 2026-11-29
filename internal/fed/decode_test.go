package fed

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

// A JSON answer is decoded as it arrives and comes out as json.Unmarshal
// would make it — a big one across many sealed frames included — while
// junk after the document, an empty answer, or a body that fails its
// signed digest is still refused.
func TestSignedGetJSONDecodesAsItStreams(t *testing.T) {
	f := newAnswerFixture(t)
	ctx := context.Background()
	type entry struct {
		Path string `json:"path"`
		Size int64  `json:"size"`
	}
	var want struct {
		Files []entry `json:"files"`
	}
	for i := range 20000 {
		want.Files = append(want.Files, entry{Path: fmt.Sprintf("Photos/%05d.jpg", i), Size: int64(i)})
	}
	doc, _ := json.Marshal(want)
	answer := func(body []byte) {
		f.answer = func(w http.ResponseWriter, sr *SealedRequest) {
			WriteRecorded(w, f.them, sr, http.StatusOK, http.Header{"Etag": {"v2"}}, body)
		}
	}

	answer(append(doc, '\n'))
	var got struct {
		Files []entry `json:"files"`
	}
	etag, err := f.s.SignedGetJSON(ctx, f.peer, "/fed/v1/files/shares/1/manifest", "", &got)
	if err != nil || etag != "v2" || !reflect.DeepEqual(got, want) {
		t.Fatalf("decoded %d files, etag %q: %v", len(got.Files), etag, err)
	}

	for name, body := range map[string][]byte{
		"junk after":  append(bytes.Clone(doc), " {}"...),
		"empty":       nil,
		"not JSON":    []byte("<html>"),
		"cut in half": doc[:len(doc)/2],
	} {
		answer(body)
		var out map[string]any
		if _, err := f.s.SignedGetJSON(ctx, f.peer, "/fed/v1/files/shares/1/manifest", "", &out); err == nil {
			t.Fatalf("%s: decoded", name)
		}
	}

	// The head promises one body and another arrives: the document parses,
	// but the digest at its end does not hold.
	f.answer = func(w http.ResponseWriter, sr *SealedRequest) {
		forgeDigest(w, f.them, sr, doc, []byte(`{"files":[]}`))
	}
	var out map[string]any
	if _, err := f.s.SignedGetJSON(ctx, f.peer, "/fed/v1/files/shares/1/manifest", "", &out); !errors.Is(err, ErrSealed) {
		t.Fatalf("a body off its digest: %v", err)
	}
}

// forgeDigest answers sr as signer, its head declaring claimed's digest
// while the body sent is body.
func forgeDigest(w http.ResponseWriter, signer *Identity, sr *SealedRequest, claimed, body []byte) {
	sum := sha256.Sum256(claimed)
	ts := uniqueStamp()
	head, _ := json.Marshal(AnswerHead{Status: http.StatusOK, Digest: hex.EncodeToString(sum[:]), Instance: signer.InstanceID, Time: ts})
	sig := signer.Sign(methodAnswer, sr.Target, ts, AnswerMaterial(http.StatusOK, sr.Bound, head))
	plain := binary.BigEndian.AppendUint32(nil, uint32(len(head)))
	plain = append(plain, head...)
	plain = binary.BigEndian.AppendUint16(plain, uint16(len(sig)))
	plain = append(append(plain, sig...), body...)
	sealed, _ := Seal(sr.Requester, sr.AnswerInfo(signer.InstanceID), plain)
	w.Write(sealed)
}

// A decoded answer is held to its cap: one byte past it is "too large",
// and a read error from below is kept apart from the decoder's.
func TestReplyReaderCaps(t *testing.T) {
	r := &replyReader{r: strings.NewReader("12345"), left: 5}
	if b, err := io.ReadAll(r); err != nil || string(b) != "12345" || r.over {
		t.Fatalf("at the cap: %q %v", b, err)
	}
	r = &replyReader{r: strings.NewReader("123456"), left: 5}
	if _, err := io.ReadAll(r); !errors.Is(err, errReplyTooLarge) || !r.over {
		t.Fatalf("past the cap: %v", err)
	}
	boom := errors.New("boom")
	r = &replyReader{r: io.MultiReader(strings.NewReader(`{"a":`), errReader{boom}), left: 100}
	var v map[string]any
	if err := decodeJSON(r, &v); err == nil || !errors.Is(r.err, boom) {
		t.Fatalf("read error: %v / %v", err, r.err)
	}
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

// A request sealed without its framed copy is the stream the server reads
// as ever — the frame, then the body — and both it and Seal size their
// buffer up front, so neither regrows (doubling): at a chunk's edges too.
func TestSealInnerRequestFramesAndSizesExactly(t *testing.T) {
	to := sealKeys(t)
	pub, _ := ParseEncKey(to.EncPublicB64())
	info := RequestInfo("POST", SealedTarget(to.InstanceID), "01FROM", to.InstanceID, "2026-11-10T10:00:00.000000001Z")
	hdr := http.Header{"Content-Type": {"application/octet-stream"}}
	frame := len(innerFrame("POST", "/fed/v1/chat/rooms/r1/blobs?offset=0", hdr))
	for _, n := range []int{0, 1, SealChunk - frame, SealChunk - frame + 1, 3*SealChunk + 5} {
		body := bytes.Repeat([]byte{'x'}, n)
		wire, err := sealInnerRequest(pub, info, "POST", "/fed/v1/chat/rooms/r1/blobs?offset=0", hdr, body)
		if err != nil {
			t.Fatal(err)
		}
		if len(wire) != sealedSize(frame+n) || cap(wire) > len(wire)+len(wire)/8+64 {
			t.Fatalf("n=%d: %d sealed bytes (cap %d), want %d", n, len(wire), cap(wire), sealedSize(frame+n))
		}
		plain, err := to.openBody(info, wire)
		if err != nil {
			t.Fatalf("n=%d: %v", n, err)
		}
		method, target, h, got, err := DecodeInnerRequest(plain)
		if err != nil || method != "POST" || target != "/fed/v1/chat/rooms/r1/blobs?offset=0" || h.Get("Content-Type") != "application/octet-stream" || !bytes.Equal(got, body) {
			t.Fatalf("n=%d: %s %s %v (%d bytes): %v", n, method, target, h, len(got), err)
		}
		whole, err := Seal(pub, info, plain)
		if err != nil || len(whole) != len(wire) || cap(whole) > len(whole)+len(whole)/8+64 {
			t.Fatalf("n=%d: Seal made %d bytes (cap %d) of %d: %v", n, len(whole), cap(whole), len(wire), err)
		}
	}
}
