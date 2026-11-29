// The sealed transport under /fed/v1: who may hold a connection, how a
// body is read and held until its signature verifies, the envelope every
// request arrives in (serveSealed), and the writer that seals and signs
// every answer on the way out. No route's own logic lives here
// (fed_plane_handlers.go, files_fed_handlers.go and the rest).
package server

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/hpke"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gitea.lan/matthew/fog/internal/fed"
	"gitea.lan/matthew/fog/internal/filesfed"
	"gitea.lan/matthew/fog/internal/store"
)

// ---- /fed/v1 (machine plane, signed requests) ----

// fedAuthed is an inner request's handler asking who sent it: the peer the
// envelope (serveSealed) authenticated — signature, replay record, keys —
// and the inner body, opened. A request that didn't arrive in the envelope
// has no sender here.
func (s *Server) fedAuthed(w http.ResponseWriter, r *http.Request, maxBody int64) (*store.FedPeer, []byte, bool) {
	fc := fedCallOf(r)
	if fc == nil || fc.peer == nil {
		fedReject(w, fed.CodeEncryptionRequired, "fed requests travel sealed, to "+fed.SealedPath)
		return nil, nil, false
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		badRequest(w, "body too large or unreadable")
		return nil, nil, false
	}
	return fc.peer, body, true
}

// maxPairBody bounds a pair request — an instance document and a secret —
// and so everything a caller without a row may send.
const maxPairBody = 64 << 10

// Capacity. Two pools, so strangers never stand between a peer and this fog.
//
// A request whose signature verifies from its headers alone — its body's
// digest declared in Fog-Content-SHA256 — is a peer's before a byte of its
// body is read: it takes one of that peer's fedPeerSlots and its body may
// take as long as it keeps arriving. Nothing a stranger does touches that
// pool, and a peer can hold no more of it than its own slots.
//
// Anything else — a pairing, a caller this fog doesn't know, headers that
// don't verify — is read unauthenticated: one of fedUnauthSlots in all and
// fedUnauthPerAddr per client address (the outer request's, as fogd's proxy
// vouches for it), no more than a pairing's worth from an unknown caller or
// fedUnauthMaxBody from a known one, and under an absolute deadline:
// fedUnauthGrace plus that much at fedUnauthMinRate. Trickling holds a slot
// no longer than that, whatever arrives.
const (
	fedUnauthSlots   = 32
	fedUnauthPerAddr = 4
	fedUnauthMaxBody = 1 << 20
	fedUnauthMinRate = 16 << 10 // bytes a second
	fedPeerSlots     = 8
)

// fedUnauthGrace is the unauthenticated phase's fixed allowance.
const fedUnauthGrace = 10 * time.Second

// fedCapacity is one server's pools (kept beside the Server rather than in
// it, so the fed plane owns them whole).
type fedCapacity struct {
	mu     sync.Mutex
	grace  time.Duration // fedUnauthGrace; a test shortens it
	unauth chan struct{}
	byAddr map[string]int
	byPeer map[int64][]*peerHold
	// spooled is the bytes on disk in fed-spool now, against fedSpoolMax.
	spooled int64
}

// peerHold is one of a peer's slots, held by a request whose headers
// verified. Until its body is in and hashes to what those headers signed,
// it may be anybody's — headers can be copied — so it is evictable: a
// later request of the peer's takes its slot, cutting its read short.
type peerHold struct {
	verified bool
	evict    func()
	start    time.Time
	read     atomic.Int64 // body bytes in so far
}

// fedEvictGrace is how long a holder is given before its rate is judged.
const fedEvictGrace = 2 * time.Second

// stalled reports whether a hold's body is arriving slower than
// fedUnauthMinRate, once it has had fedEvictGrace to start.
func (h *peerHold) stalled(now time.Time) bool {
	d := now.Sub(h.start)
	if d < fedEvictGrace {
		return false
	}
	return h.read.Load() < int64(d.Seconds()*fedUnauthMinRate)
}

var fedCapBy sync.Map // *Server -> *fedCapacity

func (s *Server) fedCap() *fedCapacity {
	c, _ := fedCapBy.LoadOrStore(s, &fedCapacity{grace: fedUnauthGrace, unauth: make(chan struct{}, fedUnauthSlots), byAddr: map[string]int{}, byPeer: map[int64][]*peerHold{}})
	return c.(*fedCapacity)
}

// fedUnauthSlots is the unauthenticated pool, as tests watch it fill.
func (s *Server) fedUnauthSlots() chan struct{} { return s.fedCap().unauth }

// takeUnauth takes a slot in the unauthenticated pool for addr, or says
// there is none.
func (c *fedCapacity) takeUnauth(addr string) (func(), bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.byAddr[addr] >= fedUnauthPerAddr {
		return nil, false
	}
	select {
	case c.unauth <- struct{}{}:
	default:
		return nil, false
	}
	c.byAddr[addr]++
	var once sync.Once
	return func() {
		once.Do(func() {
			c.mu.Lock()
			if c.byAddr[addr]--; c.byAddr[addr] <= 0 {
				delete(c.byAddr, addr)
			}
			c.mu.Unlock()
			<-c.unauth
		})
	}, true
}

// takePeer takes one of a peer's own slots for a request whose headers
// verified; evict cuts that request short if a later one needs the slot
// before its body has verified. When every slot is held, the oldest
// holder whose body hasn't verified gives way; only when all of them are
// verified requests of the peer's is the newcomer turned away.
func (c *fedCapacity) takePeer(id int64, verified bool, evict func()) (*peerHold, func(), bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	holds := c.byPeer[id]
	if len(holds) >= fedPeerSlots {
		// Only a holder whose body hasn't verified and is stalling gives
		// way: one making real progress keeps its slot.
		now := time.Now()
		k := slices.IndexFunc(holds, func(h *peerHold) bool { return !h.verified && h.stalled(now) })
		if k < 0 {
			return nil, nil, false
		}
		holds[k].evict()
		holds = slices.Delete(holds, k, k+1)
	}
	h := &peerHold{verified: verified, evict: evict, start: time.Now()}
	c.byPeer[id] = append(holds, h)
	var once sync.Once
	return h, func() {
		once.Do(func() {
			c.mu.Lock()
			hs := c.byPeer[id]
			if k := slices.Index(hs, h); k >= 0 {
				hs = slices.Delete(hs, k, k+1)
			}
			if len(hs) == 0 {
				delete(c.byPeer, id)
			} else {
				c.byPeer[id] = hs
			}
			c.mu.Unlock()
		})
	}, true
}

// verify marks a hold's body verified: from now on it is the peer's.
func (c *fedCapacity) verify(h *peerHold) {
	c.mu.Lock()
	h.verified = true
	c.mu.Unlock()
}

// fedSpoolMax bounds the fed bodies spooled to disk at once, across every
// request.
const fedSpoolMax = 1 << 30

// reserveSpool takes n bytes of the spool's allowance, or says there is
// none left.
func (c *fedCapacity) reserveSpool(n int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.spooled+n > fedSpoolMax {
		return false
	}
	c.spooled += n
	return true
}

func (c *fedCapacity) freeSpool(n int64) {
	c.mu.Lock()
	c.spooled -= n
	c.mu.Unlock()
}

// fedRouteCap is the most plaintext an inner route takes: the envelope
// carrying it is held to that while it is still arriving. Each is at least
// its handler's own limit, which still applies as the body is opened.
func fedRouteCap(method, p string) int64 {
	switch {
	case method == http.MethodGet || method == http.MethodDelete || method == http.MethodHead:
		return 64 << 10
	case p == "/fed/v1/pair":
		return maxPairBody
	case p == "/fed/v1/flare/envelope":
		return maxFedFlareBody
	case p == "/fed/v1/feedback":
		return maxFedFeedbackBody
	case method == http.MethodPatch && strings.HasPrefix(p, "/fed/v1/files/shares/"):
		return contribChunkMax
	}
	return 1 << 20
}

// The largest bodies the two ingest routes take: named because the envelope
// (fedRouteCap) and the route's own handler must agree on them.
const (
	maxFedFlareBody    = 8 << 20
	maxFedFeedbackBody = 8 << 20
)

// fedRouteGrant is the grant an inner route is refused without; a peer
// lacking it may send no more than a refusal's worth there.
func fedRouteGrant(p string) string {
	switch {
	case p == "/fed/v1/flare/envelope":
		return store.CapFlareIngest
	case p == "/fed/v1/feedback":
		return store.CapFeedbackIngest
	case p == "/fed/v1/fixes":
		return store.CapFixesShare
	case strings.HasPrefix(p, "/fed/v1/files/shares/"):
		return filesfed.CapFilesShare
	}
	return ""
}

// fedRouteMax is the largest fedRouteCap.
const fedRouteMax = contribChunkMax

// fedReadIdle is how long an authenticated peer's body may stall before
// the connection is cut: slow is fine, stopped is not.
const fedReadIdle = 30 * time.Second

// fedMemBody is how much of a fed body is held in memory while it is read;
// past it the rest is spooled to a temporary file until its signature
// verifies.
const fedMemBody = 1 << 20

// fedBody is an outer request's body as read: in memory, or spooled to a
// file once it outgrew fedMemBody, with the sha256 its signature covers.
type fedBody struct {
	mem    []byte
	file   *os.File
	size   int64
	digest string
	// spooled is what this body holds of the spool's allowance.
	spooled int64
	sp      *fedSpool
}

// fedSpool is where bodies past fedMemBody go: a folder under fog's data
// directory — not /tmp, which is memory on the systems fog runs on — and
// an allowance shared by every request.
type fedSpool struct {
	dir string
	cap *fedCapacity
}

// errFedSpoolFull: the spool's allowance is used up.
var errFedSpoolFull = errors.New("fed spool full")

var fedSpoolSwept sync.Map // dir -> struct{}

// fedSpoolFor is this server's spool, swept of a previous run's leftovers
// the first time it is used.
func (s *Server) fedSpoolFor() *fedSpool {
	dir := filepath.Join(s.cfg.DataDir, "fed-spool")
	if _, done := fedSpoolSwept.LoadOrStore(dir, struct{}{}); !done {
		os.RemoveAll(dir)
	}
	os.MkdirAll(dir, 0o700)
	return &fedSpool{dir: dir, cap: s.fedCap()}
}

func (b *fedBody) bytes() ([]byte, error) {
	if b.file == nil {
		return b.mem, nil
	}
	if _, err := b.file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	return io.ReadAll(b.file)
}

// reader reads the body again from its start, from wherever it is held.
func (b *fedBody) reader() (io.Reader, error) {
	if b.file == nil {
		return bytes.NewReader(b.mem), nil
	}
	if _, err := b.file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	return bufio.NewReaderSize(b.file, 64<<10), nil
}

func (b *fedBody) close() {
	if b.file != nil {
		b.file.Close()
		os.Remove(b.file.Name())
		b.file = nil
	}
	if b.spooled > 0 && b.sp != nil {
		b.sp.cap.freeSpool(b.spooled)
		b.spooled = 0
	}
}

// spoolWrite writes p to the spool file, against the allowance.
func (b *fedBody) spoolWrite(p []byte) error {
	if !b.sp.cap.reserveSpool(int64(len(p))) {
		return errFedSpoolFull
	}
	b.spooled += int64(len(p))
	_, err := b.file.Write(p)
	return err
}

// errFedTooLarge: the body ran past what its route takes.
var errFedTooLarge = errors.New("fed body too large")

// readFedBody reads r's body up to limit, hashing it as it comes, holding
// the first fedMemBody in memory and spooling the rest. With a deadline the
// whole body must be in by then; without one every read pushes the
// connection's deadline fedReadIdle out, so a body that keeps arriving may
// take as long as it needs and one that stops is cut off. Once the start of
// the body is in, sizeFor may lower the limit to what its inner route takes.
func readFedBody(w http.ResponseWriter, r *http.Request, limit int64, deadline time.Time, sizeFor func(prefix []byte) int64, sp *fedSpool, progress *atomic.Int64) (*fedBody, error) {
	rc := http.NewResponseController(w)
	if !deadline.IsZero() {
		rc.SetReadDeadline(deadline)
	}
	src := http.MaxBytesReader(w, r.Body, limit)
	h := sha256.New()
	b := &fedBody{sp: sp}
	buf := make([]byte, 32<<10)
	peeked := sizeFor == nil
	peek := func() {
		if peeked {
			return
		}
		peeked = true
		if l := sizeFor(b.mem); l < limit {
			limit = l
		}
	}
	for {
		if deadline.IsZero() {
			rc.SetReadDeadline(time.Now().Add(fedReadIdle))
		}
		n, err := src.Read(buf)
		if n > 0 {
			h.Write(buf[:n])
			b.size += int64(n)
			if progress != nil {
				progress.Store(b.size)
			}
			switch {
			case b.file != nil:
				if werr := b.spoolWrite(buf[:n]); werr != nil {
					b.close()
					return nil, werr
				}
			case len(b.mem)+n > fedMemBody:
				peek()
				if b.size > limit {
					return nil, errFedTooLarge
				}
				f, ferr := os.CreateTemp(sp.dir, "body-*")
				if ferr != nil {
					return nil, ferr
				}
				b.file = f
				if werr := b.spoolWrite(append(b.mem, buf[:n]...)); werr != nil {
					b.close()
					return nil, werr
				}
				b.mem = nil
			default:
				b.mem = append(b.mem, buf[:n]...)
			}
			if !peeked && len(b.mem) >= fed.PeekPrefix {
				peek()
			}
			if b.size > limit {
				b.close()
				return nil, errFedTooLarge
			}
		}
		if err == io.EOF {
			peek()
			if b.size > limit {
				b.close()
				return nil, errFedTooLarge
			}
			break
		}
		if err != nil {
			b.close()
			return nil, err
		}
	}
	rc.SetReadDeadline(time.Time{})
	b.digest = hex.EncodeToString(h.Sum(nil))
	return b, nil
}

// fedInnerPath reports whether an inner request's path is one the envelope
// may carry: a /fed/v1 route, already clean (no "..", no doubled slash — the
// mux would otherwise redirect it somewhere else), and not the envelope
// itself. The rest of fogd — the API, the UI — is never reachable this way.
func fedInnerPath(p string) bool {
	return strings.HasPrefix(p, "/fed/v1/") && path.Clean(p) == p && p != fed.SealedPath
}

// fedCall is what serveSealed hands an inner request: its authenticated
// sender, or — for the pair hop, whose sender has no row yet — the outer
// request the pair handler verifies itself.
type fedCall struct {
	peer *store.FedPeer
	pair bool
	// claimed: the outer request is already in the replay record (its
	// headers verified and were reserved), so the pair handler doesn't
	// claim it again.
	claimed bool
	// clientIP is the outer request's client address, as clientIP reads it
	// (the proxy's vouched header, or the connection's): the inner request
	// carries the proxy's own address.
	clientIP string
	// The outer request, for the pair hop.
	outer  http.Header
	target string
	wire   []byte
}

type fedCallKey struct{}

func fedCallOf(r *http.Request) *fedCall {
	fc, _ := r.Context().Value(fedCallKey{}).(*fedCall)
	return fc
}

// declaredDigest is the body digest a request declares, when it is one.
func declaredDigest(h http.Header) string {
	d := h.Get(fed.HeaderContentSHA256)
	if len(d) != 64 || strings.Trim(d, "0123456789abcdef") != "" {
		return ""
	}
	return d
}

// serveSealed is the fed plane's one door: a POST to fed.SealedPath carrying
// a sealed inner request. It authenticates the outer request — the peer by
// Fog-Instance, its signature, the replay record, its encryption key, pinned
// or learned — opens it, and dispatches the inner request to its handler,
// whose body is opened record by record as the handler reads it. An empty
// body is the connection proof. A caller with no row may only be pairing,
// sealed to the key this fog's invite carries.
//
// A refusal to a request whose signature hasn't verified goes unsigned and
// unsealed (fedWriter.finish): bound only to headers anyone can copy, a
// signed one could be relayed as this fog's answer to another request.
func (s *Server) serveSealed(fw *fedWriter, r *http.Request, next http.Handler) {
	id, err := s.fed.Identity()
	if err != nil {
		writeError(fw, err)
		return
	}
	fw.recipient, _ = fed.ParseEncKey(r.Header.Get(fed.HeaderEncKey))
	instanceID := r.Header.Get(fed.HeaderInstance)
	if instanceID == "" {
		fedReject(fw, fed.CodeMissingInstance, "missing Fog-Instance")
		return
	}
	// The outer target names its recipient (?to=), and the signature covers
	// the target: headers signed for another household — another peer of
	// the sender's, a squatter at an old address — are refused here before
	// anything else, and can't hold anything of this fog's.
	self := fed.PairRecipient(id.EncPublicB64())
	if to := r.URL.Query().Get("to"); to != id.InstanceID && to != self {
		fedReject(fw, fed.CodeWrongRecipient, "this request is addressed to another recipient")
		return
	}
	peer, peerErr := s.store.FedPeerByInstanceID(instanceID)
	known := peerErr == nil && peer.PublicKey != ""
	var pub ed25519.PublicKey
	if known {
		if pub, err = fed.ParsePublicKey(peer.PublicKey); err != nil || fed.CheckPeerRow(peer) != nil {
			// A row whose instance ID is another key's (paired before IDs
			// were checked) stands for nobody.
			pub = nil
		}
	}
	addr, _ := s.limitAddr(r)
	capy := s.fedCap()
	target, ts := r.URL.RequestURI(), r.Header.Get(fed.HeaderTimestamp)
	capy.mu.Lock()
	grace := capy.grace
	capy.mu.Unlock()

	// The fast lane: the headers verify — the peer's own, for this fog —
	// before the body. They are reserved in the replay record at once, so
	// a copy of them is refused while this one is still arriving; the
	// reservation is given up only if the body fails, and kept past the
	// latest moment any copy could still complete. Nothing is answered
	// under this fog's signature until the body verifies, and its slot is
	// one a later request of the peer's can take if this body stalls.
	declared := declaredDigest(r.Header)
	limit := fed.SealedLimit(fedRouteMax + 4 + 64<<10)
	var release func()
	var hold *peerHold
	headersAt := time.Now()
	fast := pub != nil && declared != "" && fed.VerifyDigest(pub, r.Method, target, r.Header, declared, headersAt) == nil
	reserved := ""
	defer func() {
		if reserved != "" {
			s.store.ReleaseFedRequest(reserved)
		}
	}()
	if fast {
		digest, ok := s.reserveFedRequest(fw, r.Header)
		if !ok {
			return
		}
		reserved = digest
		rc := http.NewResponseController(fw)
		h, rel, ok := capy.takePeer(peer.ID, false, func() { rc.SetReadDeadline(time.Now()) })
		if !ok {
			writeErr(fw, http.StatusServiceUnavailable, "too many requests from this peer at once; try again")
			return
		}
		hold, release = h, rel
	} else {
		rel, ok := capy.takeUnauth(addr)
		if !ok {
			writeErr(fw, http.StatusServiceUnavailable, "too many unauthenticated fed requests; try again")
			return
		}
		release = rel
		limit = fed.SealedLimit(maxPairBody + 4 + 64<<10)
		if known {
			limit = fed.SealedLimit(fedUnauthMaxBody + 4 + 64<<10)
		}
	}
	defer func() { release() }()
	if r.ContentLength > limit {
		writeErr(fw, http.StatusRequestEntityTooLarge, "body too large")
		return
	}
	// Either way the body has an absolute deadline: a fixed allowance plus
	// what it declares, at a minimum rate. A trickle holds nothing longer.
	expect := limit
	if r.ContentLength >= 0 {
		expect = r.ContentLength
	}
	deadline := time.Now().Add(grace + time.Duration(expect/fedUnauthMinRate)*time.Second)

	// The envelope is held to what its inner route takes, read from its
	// first record while the rest is still arriving — and to a refusal's
	// worth for a route this peer isn't granted. Only the size depends on
	// it: nothing is acted on before the whole body verifies.
	infoSelf := fed.RequestInfo("POST", target, instanceID, id.InstanceID, ts)
	infoPair := fed.RequestInfo("POST", target, instanceID, self, ts)
	// Each limit leaves room for the inner request's own head.
	const head = 4 + 64<<10
	sizeFor := func(prefix []byte) int64 {
		method, p, which, ok := id.PeekRoute(prefix, infoSelf, infoPair)
		switch {
		case !ok:
			return fed.SealedLimit(1<<20 + head)
		case which == 1:
			return fed.SealedLimit(maxPairBody + head)
		}
		if g := fedRouteGrant(p); g != "" && known {
			if _, granted, _ := s.store.FedCapabilityConfig(peer.ID, g, store.DirGrant); !granted {
				return fed.SealedLimit(64<<10 + head)
			}
		}
		return fed.SealedLimit(fedRouteCap(method, p) + head)
	}
	var progress *atomic.Int64
	if hold != nil {
		progress = &hold.read
	}
	body, err := readFedBody(fw, r, limit, deadline, sizeFor, s.fedSpoolFor(), progress)
	if errors.Is(err, errFedSpoolFull) {
		writeErr(fw, http.StatusServiceUnavailable, "too much is being received at once; try again")
		return
	}
	var mbe *http.MaxBytesError
	if errors.Is(err, errFedTooLarge) || errors.As(err, &mbe) {
		writeErr(fw, http.StatusRequestEntityTooLarge, "body too large for its route")
		return
	}
	if err != nil {
		badRequest(fw, "body too slow, or unreadable")
		return
	}
	defer body.close()
	if fast {
		if body.digest != declared {
			// Not the body the headers were signed for.
			fedReject(fw, fed.CodeBadSignature, "the body is not the one its signature covers")
			return
		}
		// Complete: the request is still within its window — measured from
		// its timestamp, plus the time its own body was allowed — and its
		// reservation is still the one in the record.
		if time.Since(headersAt) > deadline.Sub(headersAt) || !s.store.FedRequestHeld(reserved) || !fedStampInWindow(r.Header, deadline.Sub(headersAt)) {
			fedReject(fw, fed.CodeBadSignature, "the request completed outside its window")
			return
		}
		// The body is the one signed: the request is the peer's, and its
		// reservation is now its claim.
		reserved = ""
		capy.verify(hold)
	}

	// A pairing is sealed to the key this fog's invites carry, under the
	// name that key gives the inviter, and is the one request a caller
	// without a row may make. It is told apart by how it opens, not by who
	// sends it: a household re-pairing while still paired here, and one
	// claiming another's instance ID, both reach the pair handler, which
	// verifies the request against the key inside it and refuses a re-key.
	if body.size <= fed.SealedLimit(maxPairBody) {
		wire, err := body.bytes()
		if err != nil {
			writeError(fw, err)
			return
		}
		if sr, _, err := fed.OpenSealedRequest(id, r, wire, self); err == nil && !sr.Hello && sr.Inner.URL.Path == "/fed/v1/pair" {
			fw.answerAs(self)
			fw.bindTo(sr)
			fw.verified = false // the pair handler says when it has verified
			ctx := context.WithValue(sr.Inner.Context(), fedCallKey{}, &fedCall{pair: true, claimed: fast, outer: r.Header.Clone(), target: sr.Target, wire: wire, clientIP: addr})
			next.ServeHTTP(fw, sr.Inner.WithContext(ctx))
			return
		}
	}
	if !known {
		// The one rejection that is a fact about the relationship rather
		// than about this request. Saying so in a code is what lets the
		// caller distinguish being unpaired from being briefly broken —
		// it is the only notice an unpaired peer ever gets. It is signed:
		// bound to an instance this fog doesn't hold, it can't stand in for
		// an answer to a request this fog would take.
		fw.signUnknown = true
		fedReject(fw, fed.CodeUnknownPeer, "unknown peer")
		return
	}
	if pub == nil {
		fedReject(fw, fed.CodeKeyUnusable, "peer key unusable")
		return
	}
	if !fast {
		if err := fed.VerifyDigest(pub, r.Method, target, r.Header, body.digest, time.Now()); err != nil {
			fedReject(fw, fed.CodeBadSignature, err.Error())
			return
		}
		// Authenticated: out of the strangers' pool, into the peer's own.
		release()
		_, rel, ok := capy.takePeer(peer.ID, true, func() {})
		if !ok {
			release = func() {}
			writeErr(fw, http.StatusServiceUnavailable, "too many requests from this peer at once; try again")
			return
		}
		release = rel
	}
	// Verified, and only now answered under this fog's signature. (The
	// fast lane's reservation is already the claim; the slow lane claims
	// now, at completion, and re-checks the window.)
	fw.verified = true
	if !fast {
		if !fedStampInWindow(r.Header, deadline.Sub(headersAt)) {
			fedReject(fw, fed.CodeBadSignature, "the request completed outside its window")
			return
		}
		if !s.claimFedRequest(fw, r.Header) {
			return
		}
	}
	// The caller's encryption key: the one pinned for it, or — for a pairing
	// from before sealed bodies — the one this request presents, bound to
	// the identity key that just verified, then pinned. A request without
	// one is a fog that doesn't seal, refused; a different one is refused
	// and raised.
	encKey := peer.EncPublicKey
	presented := r.Header.Get(fed.HeaderEncKey)
	if presented == "" {
		fedReject(fw, fed.CodeEncryptionRequired, "fed bodies are sealed here; this request presents no encryption key")
		return
	}
	// The binding first: the header is just a header until the peer's
	// identity key is shown to have signed that key. An unbound key — one
	// swapped in on the way — is refused as unusable, and is no evidence the
	// peer changed anything: no pin, no alarm.
	if err := fed.VerifyEncBinding(pub, peer.InstanceID, presented, r.Header.Get(fed.HeaderEncBinding)); err != nil {
		if encKey != "" {
			fw.recipient, _ = fed.ParseEncKey(encKey)
		}
		fedReject(fw, fed.CodeEncryptionRequired, err.Error())
		return
	}
	switch {
	case encKey == "":
		if err := s.fed.PinEncKey(peer, presented); err != nil {
			fedReject(fw, fed.CodeEncKeyChanged, err.Error())
			return
		}
		encKey = presented
	case presented != encKey:
		// A key the peer's identity really bound, and not the pinned one:
		// that is the peer changing keys, which fog never accepts.
		s.fed.PinEncKey(peer, presented) // raises the notice
		fw.recipient, _ = fed.ParseEncKey(encKey)
		fedReject(fw, fed.CodeEncKeyChanged, "this request presents an encryption key other than the one pinned for its instance")
		return
	}
	if fw.recipient, err = fed.ParseEncKey(encKey); err != nil {
		fedReject(fw, fed.CodeKeyUnusable, "peer encryption key unusable")
		return
	}
	src, err := body.reader()
	if err != nil {
		writeError(fw, err)
		return
	}
	sr, err := fed.OpenSealedRequestStream(id, r, src, body.size, id.InstanceID)
	if err != nil {
		fedReject(fw, fed.CodeUnsealed, "the request does not open for this exchange")
		return
	}
	fw.bindTo(sr)
	if sr.Hello {
		// The connection proof: a signed answer, sealed to the caller, whose
		// head carries this fog's bound encryption key.
		fw.Write([]byte("{}"))
		return
	}
	if !fedInnerPath(sr.Inner.URL.Path) {
		writeErr(fw, http.StatusNotFound, "no such fed route")
		return
	}
	ctx := context.WithValue(sr.Inner.Context(), fedCallKey{}, &fedCall{peer: peer, clientIP: addr})
	next.ServeHTTP(fw, sr.Inner.WithContext(ctx))
}

// claimFedRequest writes a verified request's signature into the replay
// record, refusing it (and answering) when it is already there: the same
// signed bytes, captured and sent again inside the window.
func (s *Server) claimFedRequest(w http.ResponseWriter, h http.Header) bool {
	_, ok := s.reserveFedRequest(w, h)
	return ok
}

// fedClaimLife is how long past its timestamp a request's claim is kept: its
// window, plus the longest a body may be allowed to arrive (fedUnauthGrace
// plus the largest envelope at fedUnauthMinRate), plus a margin — so no
// copy of it can complete after its record is swept.
var fedClaimLife = fed.MaxSkew + fedUnauthGrace + time.Duration(fed.SealedLimit(fedRouteMax+4+64<<10)/fedUnauthMinRate)*time.Second + time.Minute

// fedStampInWindow re-checks a request's timestamp at completion: within
// the skew window as its headers were, widened by the time its body was
// allowed to take.
func fedStampInWindow(h http.Header, allowed time.Duration) bool {
	at, err := time.Parse(time.RFC3339, h.Get(fed.HeaderTimestamp))
	if err != nil {
		return false
	}
	d := time.Since(at)
	return d <= fed.MaxSkew+allowed && d >= -fed.MaxSkew
}

// reserveFedRequest enters a request in the replay record — kept for
// fedClaimLife past its timestamp — and returns its key, refusing (and
// answering) when it is already there.
func (s *Server) reserveFedRequest(w http.ResponseWriter, h http.Header) (string, bool) {
	at, err := time.Parse(time.RFC3339, h.Get(fed.HeaderTimestamp))
	if err != nil {
		fedReject(w, fed.CodeBadSignature, "invalid federation timestamp")
		return "", false
	}
	digest, ok := fed.RequestDigest(fed.BoundTo(h))
	if !ok {
		fedReject(w, fed.CodeBadSignature, "invalid federation signature encoding")
		return "", false
	}
	fresh, err := s.store.ClaimFedRequest(digest, at.Add(fedClaimLife))
	if err != nil {
		writeError(w, err)
		return "", false
	}
	if !fresh {
		fedReject(w, fed.CodeReplayed, "this signed request was already received")
		return "", false
	}
	return digest, true
}

// fedReject writes one fed-plane refusal: the sentence for a human reading
// logs, the code for the fog that has to decide what the refusal means.
func fedReject(w http.ResponseWriter, code, msg string) {
	writeJSON(w, http.StatusForbidden, map[string]string{"error": msg, "code": code})
}

// writeFedSignedJSON writes a fed-plane answer. It is sealed to the
// requester and signed for its request on the way out, by the fed
// middleware (fedWriter) — as every answer on /fed/v1 is.
func (s *Server) writeFedSignedJSON(w http.ResponseWriter, r *http.Request, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		writeError(w, err)
		return
	}
	s.writeFedSignedBytes(w, r, body)
}

// writeFedSignedBytes writes an already-marshaled answer — a response
// served from an idempotency cache (a replayed connect) too: it is sealed
// and signed afresh for the exchange it answers.
func (s *Server) writeFedSignedBytes(w http.ResponseWriter, r *http.Request, body []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	w.Write(body)
}

// serveFedFile streams a file as a fed answer: its head signed with the
// file's digest, its bytes sealed record by record to the requester, and
// checked against that digest by the requester as they land.
func (s *Server) serveFedFile(w http.ResponseWriter, r *http.Request, f io.ReadSeeker, size int64, sha string) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		writeError(w, err)
		return
	}
	if err := fedWriterOf(w).stream(s, http.StatusOK, sha, f); err != nil {
		s.log.Debug("fed file answer", "path", r.URL.Path, "err", err)
	}
}

// writeFedNotModified tags the response with etag and, when the peer
// already holds that version, answers 304 and reports true: the caller is
// done. The ETag rides in the answer's signed head, so the 304 confirms that
// version, to that request.
func (s *Server) writeFedNotModified(w http.ResponseWriter, r *http.Request, etag string) bool {
	w.Header().Set("ETag", etag)
	if r.Header.Get("If-None-Match") != etag {
		return false
	}
	w.WriteHeader(http.StatusNotModified)
	return true
}

// maxFedAnswer caps a buffered fed answer (a manifest can run to megabytes)
// and an incoming envelope. Files stream (serveFedFile) and are not held.
const maxFedAnswer = 64 << 20

// fedPlane is the fed plane's door on the wire. Every /fed/v1 exchange is
// one shape: a POST to fed.SealedPath carrying the real request sealed, and
// a 200 carrying the real answer sealed — its status and headers inside,
// signed. serveSealed authenticates and opens the request and dispatches it
// to its handler; fedWriter seals and signs whatever the handler answers.
// Handlers write plain answers as they always have; this is the one place
// requests are opened and answers sealed, so nothing crosses unsealed by an
// oversight. Any other /fed/v1 path is refused: nothing is served outside
// the envelope.
func (s *Server) fedPlane(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/fed/v1/") {
			next.ServeHTTP(w, r)
			return
		}
		if r.URL.Path != fed.SealedPath || r.Method != http.MethodPost {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "fed requests travel sealed, to " + fed.SealedPath,
				"code": fed.CodeEncryptionRequired})
			return
		}
		fw := &fedWriter{ResponseWriter: w, outer: r}
		if id, err := s.fed.Identity(); err == nil {
			fw.self = id.InstanceID
		}
		defer fw.finish(s)
		s.serveSealed(fw, r, next)
	})
}

// fedWriter holds an answer back until the handler is done, then seals and
// signs it in the envelope; a streamed file it seals and signs as it goes.
type fedWriter struct {
	http.ResponseWriter
	outer     *http.Request
	sr        *fed.SealedRequest
	status    int
	header    http.Header // the inner answer's headers
	body      bytes.Buffer
	overflow  bool
	finished  bool
	recipient hpke.PublicKey // the requester's encryption key, once known
	self      string         // who answers, as the sealing names it
	// verified: the request's signature verified, so its answer may be
	// signed and sealed, bound to it. Until then a refusal goes out plain
	// and unsigned — the requester treats it as nobody's word.
	verified bool
	// signUnknown: unknown_peer is signed though nothing verified (see
	// serveSealed).
	signUnknown bool
}

// fedWriterOf finds the fed middleware's writer under w; a handler called
// outside it (a test calling one directly) gets a detached one.
func fedWriterOf(w http.ResponseWriter) *fedWriter {
	for {
		switch v := w.(type) {
		case *fedWriter:
			return v
		case interface{ Unwrap() http.ResponseWriter }:
			w = v.Unwrap()
		default:
			return &fedWriter{}
		}
	}
}

func (fw *fedWriter) sealTo(pk hpke.PublicKey)     { fw.recipient = pk }
func (fw *fedWriter) answerAs(self string)         { fw.self = self }
func (fw *fedWriter) bindTo(sr *fed.SealedRequest) { fw.sr = sr }

// Header is the inner answer's: none of it reaches the wire outside the seal.
func (fw *fedWriter) Header() http.Header {
	if fw.header == nil {
		fw.header = http.Header{}
	}
	return fw.header
}

func (fw *fedWriter) WriteHeader(code int) {
	if fw.status == 0 {
		fw.status = code
	}
}

func (fw *fedWriter) Write(p []byte) (int, error) {
	if fw.finished {
		return 0, errors.New("fed answer already sent")
	}
	if fw.status == 0 {
		fw.status = http.StatusOK
	}
	if fw.body.Len()+len(p) > maxFedAnswer {
		fw.overflow = true
		return len(p), nil
	}
	return fw.body.Write(p)
}

// Flush is a no-op: nothing leaves before the answer is sealed.
func (fw *fedWriter) Flush() {}

func (fw *fedWriter) Unwrap() http.ResponseWriter { return fw.ResponseWriter }

// binding is what the answer is bound and sealed to: the outer request.
func (fw *fedWriter) binding() (target string, b fed.Bound, info []byte) {
	if fw.sr != nil {
		return fw.sr.Target, fw.sr.Bound, fw.sr.AnswerInfo(fw.self)
	}
	b = fed.BoundTo(fw.outer.Header)
	target = fw.outer.URL.RequestURI()
	return target, b, fed.AnswerInfo("POST", target, b.Instance, b.Sig, fw.self)
}

// answerHeader is the inner answer's headers as they go into its head.
func (fw *fedWriter) answerHeader() http.Header {
	h := fw.Header().Clone()
	h.Del("Content-Length")
	return h
}

// stream answers with a file: its head signed with the file's digest now,
// then its bytes sealed record by record straight to the wire.
func (fw *fedWriter) stream(s *Server, status int, sha string, src io.Reader) error {
	if fw.recipient == nil || fw.outer == nil {
		return errors.New("no encryption key to seal a file to")
	}
	id, err := s.fed.Identity()
	if err != nil {
		return err
	}
	fw.finished = true
	target, b, info := fw.binding()
	return fed.WriteSealedAnswer(fw.ResponseWriter, id, fw.recipient, info, target, b, status, fw.answerHeader(), sha, src)
}

func (fw *fedWriter) finish(s *Server) {
	if fw.finished || fw.ResponseWriter == nil || fw.outer == nil {
		return
	}
	fw.finished = true
	status := fw.status
	if status == 0 {
		status = http.StatusOK
	}
	plain := fw.body.Bytes()
	if fw.overflow {
		status, plain = http.StatusInternalServerError, []byte(`{"error":"answer too large"}`)
	}
	id, err := s.fed.Identity()
	if !fw.verified && !fw.signUnknown {
		// A refusal to a request nothing has verified: plain, unsigned.
		if status < 400 {
			status, plain = http.StatusForbidden, []byte(`{"error":"not verified","code":"`+fed.CodeBadSignature+`"}`)
		}
		h := fw.ResponseWriter.Header()
		h.Set("Content-Type", "application/json")
		fw.ResponseWriter.WriteHeader(status)
		fw.ResponseWriter.Write(plain)
		return
	}
	if fw.recipient == nil || err != nil {
		// No key to seal to: not a fog asking (no key presented). It gets
		// the refusal's status and code in the clear, and nothing else — a
		// 2xx with no one to seal it to never leaves.
		if status < 400 {
			status, plain = http.StatusForbidden, []byte(`{"error":"fed requests are sealed","code":"`+fed.CodeEncryptionRequired+`"}`)
		}
		h := fw.ResponseWriter.Header()
		h.Set("Content-Type", "application/json")
		fw.ResponseWriter.WriteHeader(status)
		fw.ResponseWriter.Write(plain)
		return
	}
	sum := sha256.Sum256(plain)
	target, b, info := fw.binding()
	if err := fed.WriteSealedAnswer(fw.ResponseWriter, id, fw.recipient, info, target, b, status, fw.answerHeader(),
		hex.EncodeToString(sum[:]), bytes.NewReader(plain)); err != nil {
		s.log.Debug("fed answer", "err", err)
	}
}

// fedDecode reads a verified peer request's JSON body into v, answering
// 400 and reporting false when it isn't one.
func fedDecode(w http.ResponseWriter, body []byte, v any) bool {
	if err := json.Unmarshal(body, v); err != nil {
		badRequest(w, "invalid body")
		return false
	}
	return true
}
