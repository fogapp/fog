// The fed plane's own routes: pairing, the heartbeat, and a peer's
// forwarded errors. They run inside the sealed transport (fed_transport.go).
package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"gitea.lan/matthew/fog/internal/auth"
	"gitea.lan/matthew/fog/internal/fed"
	"gitea.lan/matthew/fog/internal/flare"
	"gitea.lan/matthew/fog/internal/store"
)

// handleFedPair serves the inviter's side of the handshake. The one /fed/v1
// route not authenticated by a stored peer key: the invite secret is the
// credential, and the joiner's signature (verified against the key inside
// its own request) proves possession, bootstrapping the signed channel.
func (s *Server) handleFedPair(w http.ResponseWriter, r *http.Request) {
	// serveSealed opened the envelope with the key this fog's invites
	// carry; a pair request that wasn't sealed to it never got here.
	fc := fedCallOf(r)
	if fc == nil || !fc.pair {
		fedReject(w, fed.CodeEncryptionRequired, "pair requests are sealed to the key the invite carries")
		return
	}
	plain, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPairBody))
	if err != nil {
		badRequest(w, "body too large or unreadable")
		return
	}
	// The rate limit is the invite's own for a request that names a live
	// invite, and the caller's address's for one that doesn't: guessing at
	// secrets uses up only the guesser's allowance, never the joiner's who
	// holds the real code. The address is the outer request's, as fogd's
	// proxy vouched for it — never anything the sealed request says.
	var probe struct {
		Secret string `json:"secret"`
	}
	json.Unmarshal(plain, &probe)
	digest := auth.DigestToken(probe.Secret)
	if probe.Secret != "" && s.store.FedInviteOpen(digest) {
		if !limit(w, s.limiter, "fed-pair-invite:"+digest, "rate limited") {
			return
		}
	} else if !s.stranger("fed-pair").Allow(auth.AddrKey(fc.clientIP)) {
		writeErr(w, http.StatusTooManyRequests, "rate limited") // signin_handlers_limits.go
		return
	}
	id, err := s.fed.Identity()
	if err != nil {
		writeError(w, err)
		return
	}
	var req fed.PairRequest
	if err := json.Unmarshal(plain, &req); err != nil || req.Secret == "" {
		badRequest(w, "invalid pair request")
		return
	}
	inst := req.Instance
	if inst.InstanceID == "" || inst.PublicKey == "" || inst.Name == "" {
		badRequest(w, "pair request missing instance identity")
		return
	}
	pub, err := fed.ParsePublicKey(inst.PublicKey)
	if err != nil {
		badRequest(w, "invalid instance public key")
		return
	}
	// The joiner's encryption key, bound to its identity: the answer is
	// sealed to it, and it is pinned with the peer.
	if err := inst.CheckEncBinding(); err != nil {
		fedReject(w, fed.CodeEncryptionRequired, err.Error())
		return
	}
	joinerKey, _ := fed.ParseEncKey(inst.EncryptionKey)
	fedWriterOf(w).sealTo(joinerKey)
	// The outer request is the joiner's, signed with the key inside its own
	// document, under the instance it names.
	if fc.outer.Get(fed.HeaderInstance) != inst.InstanceID {
		forbidden(w, "instance header does not match the pair request")
		return
	}
	if err := fed.Verify(pub, "POST", fc.target, fc.outer, fc.wire, time.Now()); err != nil {
		forbidden(w, err.Error())
		return
	}
	fedWriterOf(w).verified = true
	if !fc.claimed && !s.claimFedRequest(w, fc.outer) {
		return
	}
	// A new pairing needs both instance IDs key-bound; that is settled
	// before the invite is spent. (A household already held here re-pairs
	// under the rules it was paired under.)
	if prior, err := s.store.FedPeerByInstanceID(inst.InstanceID); err != nil || prior.PublicKey == "" {
		switch err := s.fed.CanPairNew(inst.InstanceID); {
		case errors.Is(err, fed.ErrLegacySelf):
			forbidden(w, "refused: the inviting fog's identity predates key-bound instance IDs; its operator must renew it before it can pair with a new household")
			return
		case errors.Is(err, fed.ErrLegacyPeer):
			forbidden(w, "refused: your fog's identity predates key-bound instance IDs; renew it on your Connect page to pair with a new household")
			return
		case err != nil:
			writeError(w, err)
			return
		}
	}
	invite, err := s.store.ClaimFedInvite(auth.DigestToken(req.Secret), inst.InstanceID)
	if err != nil {
		// Wrong, spent, and expired secrets are indistinguishable on purpose.
		forbidden(w, "invite is invalid, expired, or already used")
		return
	}
	// Only after the claim: whether an instance is paired here is not
	// something to tell a caller without a valid invite. A refused claim
	// stays spent — whoever presented it named a household it isn't.
	prior, held := s.store.FedPeerByInstanceID(inst.InstanceID)
	// Decided from this side's own records: a row here is a peer here.
	// unpaired_at is no such record — it is the peer's own word, stamped
	// from its unknown_peer answers, and a peer could stamp it at will
	// before re-pairing with a leaked invite. Only the operator removing
	// the row makes a household new again.
	existed := held == nil && prior.PublicKey != ""
	peer, err := s.fed.StorePairedPeer(&inst, inst.URL)
	if errors.Is(err, fed.ErrKeyConflict) || errors.Is(err, fed.ErrPairWithSelf) {
		s.auditAs("federation", "federation.pair.refused", inst.InstanceID, map[string]any{"role": "inviter", "reason": err.Error()})
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	// Apply the grants pre-selected when the invite was minted — to a new
	// peer only. A household already paired here keeps exactly the grants
	// its row has: an invite minted for someone else (a leaked one, or one
	// meant for another household) never widens what an existing peer may
	// do without the operator changing it on the peer itself.
	var grants []inviteGrant
	json.Unmarshal([]byte(invite.Grants), &grants)
	grantNames := []string{}
	if existed {
		if len(grants) > 0 {
			s.store.CreateNotice("fed-pair-invite-unused", peer.Name,
				peer.DisplayName()+" re-paired with an invite meant to grant more",
				peer.DisplayName()+" is already paired here and used an invite to re-pair. The grants that invite carried were "+
					"not applied: an existing peer keeps the grants it has. Change them on the peer if you meant to.")
		}
		grants = nil
	}
	for _, g := range grants {
		cfg := "{}"
		if len(g.Config) > 0 {
			cfg = string(g.Config)
		}
		if err := s.store.SetFedCapability(peer.ID, g.Capability, store.DirGrant, cfg); err != nil {
			writeError(w, err)
			return
		}
		grantNames = append(grantNames, g.Capability)
	}
	if !existed {
		if err := s.grantDirectoryByDefault(peer.ID); err != nil {
			writeError(w, err)
			return
		}
	}
	// What the handshake itself proved: they are live, and their version.
	if err := s.store.MarkFedPeerPaired(peer.ID, inst.FogVersion); err != nil {
		writeError(w, err)
		return
	}
	s.auditAs("federation", "federation.pair", peer.Name, map[string]any{"role": "inviter", "instance": inst.InstanceID, "refreshed": existed})

	doc, err := s.fed.InstanceDoc()
	if err != nil {
		writeError(w, err)
		return
	}
	docJSON, _ := json.Marshal(doc)
	// The inviter's side: a peer just joined us, and no operator here
	// clicked anything to make it happen. This is the notice that matters
	// most — without it the new household is invisible to local apps until
	// someone opens a settings page.
	s.notifyAppsDirectoryChanged(DirChangePaired)
	writeJSON(w, http.StatusOK, fed.PairResponse{
		Instance: docJSON,
		Grants:   grantNames,
		Sig:      fed.PairSign(id, req.Secret, docJSON),
	})
}

// handleFedFlareEnvelope receives a peer's error-envelope batch: same
// pipeline as local app ingest from the parser down, but the caller is
// authenticated by its request signature and must hold a flare.ingest grant
// here.
func (s *Server) handleFedFlareEnvelope(w http.ResponseWriter, r *http.Request) {
	peer, body, ok := s.fedAuthed(w, r, maxFedFlareBody)
	if !ok {
		return
	}
	if _, granted, _ := s.store.FedCapabilityConfig(peer.ID, store.CapFlareIngest, store.DirGrant); !granted {
		forbidden(w, "this peer is not granted flare.ingest here")
		return
	}
	if !limit(w, s.flareLimiter, "peer:"+peer.Name, "rate limited") {
		return
	}
	env, err := flare.ParseEnvelope(bytes.NewReader(body))
	if err != nil {
		badRequest(w, "invalid envelope: "+err.Error())
		return
	}
	accepted := 0
	for _, item := range env.Items {
		if item.Type != "event" {
			continue
		}
		if _, err := s.flareProc.IngestPeerEvent(peer, item.Payload); err != nil {
			s.log.Warn("peer ingest", "peer", peer.Name, "err", err)
			continue
		}
		accepted++
	}
	s.store.TouchFedPeerSeen(peer.ID)
	// Signed: the sender deletes its outbox rows on this answer, so it must
	// be able to prove the answer came from us and not from whatever now
	// owns an address we used to have.
	s.writeFedSignedJSON(w, r, map[string]any{"accepted": accepted})
}

// handleFedHeartbeat answers a peer's dial: record what they sent, respond
// with our side of the same exchange.
func (s *Server) handleFedHeartbeat(w http.ResponseWriter, r *http.Request) {
	peer, body, ok := s.fedAuthed(w, r, 1<<20)
	if !ok {
		return
	}
	var theirs fed.HeartbeatPayload
	if !fedDecode(w, body, &theirs) {
		return
	}
	// The request signature verified (fedAuthed), so the payload carries the
	// peer's own authority — unless a later one already landed, in which
	// case this is a replay or a crossing and changes nothing. It is still
	// answered: the caller is the peer, and our side of the exchange is
	// computed fresh.
	switch err := s.fed.RecordPeerPayload(peer.ID, &theirs, r.Header.Get(fed.HeaderTimestamp)); {
	case errors.Is(err, fed.ErrStalePayload):
	case err != nil:
		writeError(w, err)
		return
	default:
		// Heartbeats are frequent and mostly say nothing new; the
		// fingerprint gate decides whether this one moved anything an app
		// can see.
		s.notifyAppsDirectoryChanged(DirChangeAdvertised)
	}
	ours, err := s.fed.PayloadFor(peer)
	if err != nil {
		writeError(w, err)
		return
	}
	s.writeFedSignedJSON(w, r, ours)
}
