// Federation as the operator sees it, under /api/federation with session
// auth like the rest of the control plane: this instance's identity,
// pairing (invites out, joins in) and per-peer capability configuration.
// The machine-facing /fed/v1 plane peers dial is fed_transport.go (the
// sealed envelope) and fed_plane_handlers.go (its routes).
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"gitea.lan/matthew/fog/internal/auth"
	"gitea.lan/matthew/fog/internal/fed"
	"gitea.lan/matthew/fog/internal/feedback"
	"gitea.lan/matthew/fog/internal/filesfed"
	"gitea.lan/matthew/fog/internal/store"
)

const inviteTTL = 24 * time.Hour

// fedCapabilities is the registry: every capability a peer row can hold, in
// either direction. Unknown names are rejected at the API edge.
var fedCapabilities = map[string]bool{
	store.CapFlareIngest:     true,
	store.CapFeedbackIngest:  true,
	store.CapAppsDirectory:   true,
	store.CapAppsIntroduce:   true,
	filesfed.CapFilesShare:   true,
	store.CapPeopleDirectory: true,
	store.CapPeopleVisit:     true,
	store.CapFixesShare:      true,
}

// defaultDirectoryConfig is what a new pairing shares: every active member
// (docs/signin-contract.md — friction is the bigger risk between
// households that chose to pair). The operator narrows it per peer.
const defaultDirectoryConfig = `{"people":"members"}`

// grantDirectoryByDefault shares the household's people with a new peer,
// unless this pairing already says otherwise.
func (s *Server) grantDirectoryByDefault(peerID int64) error {
	if _, granted, _ := s.store.FedCapabilityConfig(peerID, store.CapPeopleDirectory, store.DirGrant); granted {
		return nil
	}
	return s.store.SetFedCapability(peerID, store.CapPeopleDirectory, store.DirGrant, defaultDirectoryConfig)
}

// ---- /api/federation (session-authed) ----

type fedPeerView struct {
	store.FedPeer
	Online       bool                  `json:"online"`
	Capabilities []store.FedCapability `json:"capabilities"`
	// DialError is set while our dials toward this peer keep failing —
	// which can be true at the same time as Online (they still reach us).
	// Two directions, two facts; hiding one behind the other is how a
	// moved peer stayed green for days.
	DialError        string `json:"dialError,omitempty"`
	DialFailingSince string `json:"dialFailingSince,omitempty"`
	// Files across peers, for the map's flow labels.
	FilesShared   int `json:"filesShared"`
	FilesReceived int `json:"filesReceived"`
	// PersonAddresses says whether every person this peer advertises
	// carries a person address (docs/signin-contract.md): an app that
	// names people across households keeps accepting handle-form addresses
	// until every peer does.
	PersonAddresses bool `json:"personAddresses"`
	// Fingerprint is the peer's key as a person reads it (see
	// fed.Fingerprint); FingerprintFull is the whole digest.
	Fingerprint     string `json:"fingerprint,omitempty"`
	FingerprintFull string `json:"fingerprintFull,omitempty"`
	// The link as this side's heartbeats measured it. RttMs is absent until
	// a dial has been answered since fogd started; LinkAnswered of
	// LinkAttempts is how many of the recent dials got any answer. Peers
	// we never dial (no address) carry none of these.
	RttMs        *int   `json:"rttMs,omitempty"`
	RttAt        string `json:"rttAt,omitempty"`
	LinkAnswered int    `json:"linkAnswered"`
	LinkAttempts int    `json:"linkAttempts"`
}

// peerFacts is what the peer list shows per peer but reads in bulk: one
// query per table for every peer, not three per peer.
type peerFacts struct {
	caps         map[int64][]store.FedCapability
	shares, subs map[int64]int
}

// peerFacts loads them. A failed read shows as empty, as a failed per-peer
// read always did: the list is still worth showing.
func (s *Server) peerFacts() peerFacts {
	var f peerFacts
	f.caps, _ = s.store.AllFedCapabilities()
	f.shares, f.subs, _ = s.store.FileFedCountsByPeer()
	return f
}

func (s *Server) fedPeerView(p store.FedPeer, facts peerFacts) fedPeerView {
	caps := facts.caps[p.ID]
	if caps == nil {
		caps = []store.FedCapability{}
	}
	view := fedPeerView{FedPeer: p, Online: fed.Online(&p, time.Now()), Capabilities: caps,
		FilesShared: facts.shares[p.ID], FilesReceived: facts.subs[p.ID]}
	if errMsg, since, failing := s.fed.DialStatus(p.Name); failing {
		view.DialError = errMsg
		view.DialFailingSince = since.UTC().Format(time.RFC3339)
	}
	view.Fingerprint, view.FingerprintFull = fed.Fingerprint(p.PublicKey)
	view.PersonAddresses = true
	for _, dp := range fed.PeerPeople(&p) {
		if dp.Address == "" {
			view.PersonAddresses = false
		}
	}
	if ls := s.fed.LinkStatus(p.ID); ls.Attempts > 0 {
		view.LinkAnswered, view.LinkAttempts = ls.Answered, ls.Attempts
		if ls.Measured {
			ms := int(ls.RTT.Round(time.Millisecond) / time.Millisecond)
			view.RttMs = &ms
			view.RttAt = ls.RTTAt.UTC().Format(time.RFC3339)
		}
	}
	return view
}

// peerFromPath resolves the {id} path segment to a paired peer: 404 when
// there is no such peer, 500 when the lookup itself failed.
func (s *Server) peerFromPath(w http.ResponseWriter, r *http.Request) (*store.FedPeer, bool) {
	id, ok := pathInt64(w, r, "id")
	if !ok {
		return nil, false
	}
	peer, err := s.store.FedPeerByID(id)
	if errors.Is(err, store.ErrNotFound) {
		notFound(w, "peer not found")
		return nil, false
	}
	if err != nil {
		writeError(w, err)
		return nil, false
	}
	return peer, true
}

// handleGetFederation is the Connect page's single read. Opening the page
// is what mints the instance identity — federation costs nothing until the
// operator first looks at it.
func (s *Server) handleGetFederation(w http.ResponseWriter, r *http.Request) {
	doc, err := s.fed.InstanceDoc()
	if err != nil {
		writeError(w, err)
		return
	}
	peers, err := s.store.ListFedPeers()
	if err != nil {
		writeError(w, err)
		return
	}
	views := make([]fedPeerView, 0, len(peers))
	facts := s.peerFacts()
	for _, p := range peers {
		views = append(views, s.fedPeerView(p, facts))
	}
	invites, err := s.store.ListOpenFedInvites()
	if err != nil {
		writeError(w, err)
		return
	}
	if invites == nil {
		invites = []store.FedInvite{}
	}
	writeJSON(w, http.StatusOK, federationInfo{
		Identity:     identityView(doc),
		Invites:      invites,
		Peers:        views,
		Reachability: s.computeReachability(),
	})
}

// federationInfo is the Connect page's one read. Its fields are in
// alphabetical order, as they came out when this was built as a map.
type federationInfo struct {
	Identity     fedIdentityView   `json:"identity"`
	Invites      []store.FedInvite `json:"invites"`
	Peers        []fedPeerView     `json:"peers"`
	Reachability fedReachability   `json:"reachability"`
}

// fedIdentityView is the instance document as the page shows it: the wire
// document plus the key's fingerprint, which is derived rather than
// exchanged (the document's bytes are what pairing signs, so it stays as
// it is on the wire).
type fedIdentityView struct {
	*fed.InstanceDoc
	Fingerprint     string `json:"fingerprint,omitempty"`
	FingerprintFull string `json:"fingerprintFull,omitempty"`
	// KeyBound: the instance ID is derived from the identity key. A fog
	// whose ID predates that pairs with no new household until it renews
	// (POST /api/federation/identity/renew).
	KeyBound bool `json:"keyBound"`
}

func identityView(doc *fed.InstanceDoc) fedIdentityView {
	short, full := fed.Fingerprint(doc.PublicKey)
	return fedIdentityView{InstanceDoc: doc, Fingerprint: short, FingerprintFull: full, KeyBound: fed.IsDerivedInstanceID(doc.InstanceID)}
}

// renewImpact is what renewing this fog's identity would cut off: the
// households paired with it, which know it by the old ID and key, and the
// apps that sign people in with fog.
type renewImpact struct {
	Error      string   `json:"error"`
	Households []string `json:"households"`
	// SigninApps are the apps that sign people in with fog. Every person's
	// sub carries this fog's instance ID; apps on fog-client carry each
	// person over at their next sign-in (fog_previous_sub), any other sees
	// everyone as new.
	SigninApps []string `json:"signinApps"`
}

// handleRenewFedIdentity replaces an identity from before key-bound IDs
// with a key-bound one, so this fog can pair with new households. It is
// never done quietly: when anything knows this fog by its old ID — a paired
// household, an app that signs people in with fog —
// the request must carry {"breakPairings": true},
// and without it the answer is a 409 that says exactly what would stop
// working. Peer rows are kept, so pairing again refreshes each in place.
func (s *Server) handleRenewFedIdentity(w http.ResponseWriter, r *http.Request) {
	var req struct {
		BreakPairings bool `json:"breakPairings"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if !s.fed.LegacyIdentity() {
		writeErr(w, http.StatusConflict, fed.ErrNotLegacy.Error())
		return
	}
	var impact renewImpact
	for _, p := range mustList(s.store.ListFedPeers()) {
		if p.PublicKey != "" {
			impact.Households = append(impact.Households, p.DisplayName())
		}
	}
	clients, err := s.store.AllOIDCClients()
	if err != nil {
		writeError(w, err)
		return
	}
	for _, c := range clients {
		name := c.ClientID
		if app, err := s.store.AppByID(c.AppID); err == nil {
			name = app.Name
		}
		impact.SigninApps = append(impact.SigninApps, name)
	}
	if impact.breaks() && !req.BreakPairings {
		impact.Error = renewWarning(impact)
		if impact.Households == nil {
			impact.Households = []string{}
		}
		if impact.SigninApps == nil {
			impact.SigninApps = []string{}
		}
		writeJSON(w, http.StatusConflict, impact)
		return
	}
	oldID, newID, err := s.fed.RenewIdentity()
	if err != nil {
		writeError(w, err)
		return
	}
	if impact.breaks() {
		s.store.CreateNotice("fed-identity-renewed", "federation", "This fog has a new identity", renewWarning(impact)+" It is done"+renewAfterword(impact))
	}
	s.audit(r, "federation.identity.renew", newID, map[string]any{"from": oldID, "households": len(impact.Households),
		"signinApps": len(impact.SigninApps)})
	s.handleGetFederation(w, r)
}

// renewWarning says, in the operator's terms, what renewing cuts off.
func renewWarning(i renewImpact) string {
	msg := "Renewing gives this fog a new identity, so it can pair with new households."
	if n := len(i.Households); n > 0 {
		msg += fmt.Sprintf(" The %d household(s) paired with it — %s — know it by the old one and will stop recognising it; each must be paired again.", n, strings.Join(i.Households, ", "))
	}
	if n := len(i.SigninApps); n > 0 {
		msg += fmt.Sprintf(" The %d app(s) that sign people in with fog — %s — know each person by this identity too. An app on fog-client finds each person again the next time they sign in; any other will see everyone as someone new.", n, strings.Join(i.SigninApps, ", "))
	}
	return msg
}

// breaks says whether anything knows this fog by its current identity, so
// renewing must be confirmed first.
func (i renewImpact) breaks() bool {
	return len(i.Households) > 0 || len(i.SigninApps) > 0
}

// renewAfterword is what the Inbox notice asks of the operator once it is
// done: pairing again only when households were paired.
func renewAfterword(i renewImpact) string {
	if len(i.Households) > 0 {
		return ": pair again with each household."
	}
	return "."
}

// fedReachability is the honest answer to "can another household dial this
// instance?" — surfaced on the Connect page so a dial-out-only box is a
// stated fact with a next step, not a silent mystery a peer discovers by
// timing out. The federation design tolerates one unreachable side (a
// heartbeat *response* carries our own payload, so a reachable peer keeps us
// both fresh), which is why Reachable=false is a soft state with advice, never
// an error.
type fedReachability struct {
	Reachable bool        `json:"reachable"`
	URL       string      `json:"url,omitempty"`
	Via       string      `json:"via" ts:"\"advertised\" | \"domain\" | \"none\""` // "advertised" | "domain" | "none"
	Tunnel    tunnelReach `json:"tunnel"`
	Advice    string      `json:"advice,omitempty"`
}

// tunnelReach is the Cloudflare tunnel's bearing on reachability: fog can keep
// the connector alive, but the public hostname lives in the Zero Trust
// dashboard, so knowing the tunnel is *up* is what lets us tell the operator
// the one remaining step (advertise that hostname) rather than guess it.
type tunnelReach struct {
	Configured bool `json:"configured"` // a tunnel token is saved
	Running    bool `json:"running"`
}

func (s *Server) computeReachability() fedReachability {
	var r fedReachability
	r.URL = s.fed.AdvertisedURL()
	r.Reachable = r.URL != ""

	override, _ := s.store.GetSetting(fed.SettingAdvertisedURL)
	domain, _ := s.store.GetSetting(store.SettingBaseDomain)
	switch {
	case override != "":
		r.Via = "advertised"
	case domain != "":
		r.Via = "domain"
	default:
		r.Via = "none"
	}

	if s.tunnel != nil {
		ts := s.tunnel.Status()
		r.Tunnel = tunnelReach{Configured: ts.TokenConfigured, Running: ts.Running}
	}

	if r.Reachable {
		return r
	}
	switch {
	case r.Tunnel.Running:
		r.Advice = "Your Cloudflare tunnel is running — set its public hostname as the advertised URL so peers can dial you directly."
	case r.Tunnel.Configured:
		r.Advice = "A Cloudflare tunnel is configured but not running. Start it, then advertise its hostname so peers can reach you."
	default:
		r.Advice = "No household can dial you yet. Set a domain, or run a Cloudflare tunnel and advertise its hostname. Until then you can still federate with any peer that is reachable itself — one reachable side keeps both in sync."
	}
	return r
}

func (s *Server) handlePutFederationIdentity(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URL string `json:"url"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	req.URL = strings.TrimRight(strings.TrimSpace(req.URL), "/")
	if req.URL != "" && !strings.HasPrefix(req.URL, "http") {
		badRequest(w, "advertised URL must start with http:// or https://")
		return
	}
	if err := s.store.SetSetting(fed.SettingAdvertisedURL, req.URL); err != nil {
		writeError(w, err)
		return
	}
	s.audit(r, "federation.identity.update", "", map[string]any{"urlSet": req.URL != ""})
	s.handleGetFederation(w, r)
}

// inviteGrant is one capability pre-selected at invite time, applied as a
// grant row the moment the invite is claimed.
type inviteGrant struct {
	Capability string          `json:"capability"`
	Config     json.RawMessage `json:"config,omitempty"`
}

func (s *Server) handleCreateFedInvite(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Grants []inviteGrant `json:"grants"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	for _, g := range req.Grants {
		if !fedCapabilities[g.Capability] {
			badRequest(w, "unknown capability "+g.Capability)
			return
		}
		// An invite's grants land unseen when it is claimed, so they meet
		// the same config rules an edit does, now.
		if err := checkCapabilityConfig(fed.CapabilityChange{Capability: g.Capability, Direction: store.DirGrant,
			Config: string(g.Config), Enabled: true}); err != nil {
			badRequest(w, err.Error())
			return
		}
	}
	url := s.fed.AdvertisedURL()
	if url == "" {
		// No domain or advertised URL — fall back to the address the
		// operator reached this UI at, exactly as joins do. A LAN-only box
		// can still mint invites for LAN peers; refusing here used to leave
		// a moved, domainless instance unable to even start a re-pair.
		url = requestBaseURL(r)
	}
	if url == "" {
		badRequest(w, "this instance has no reachable URL yet — set a domain (or an advertised URL) so the other side can dial it")
		return
	}
	if _, err := s.fed.Identity(); err != nil {
		writeError(w, err)
		return
	}
	if s.fed.LegacyIdentity() {
		writeErr(w, http.StatusConflict, fed.ErrLegacySelf.Error())
		return
	}
	secret, digest := auth.NewToken()
	grantsJSON, _ := json.Marshal(req.Grants)
	expires := time.Now().UTC().Add(inviteTTL).Format(time.RFC3339)
	invite, err := s.store.CreateFedInvite(digest, string(grantsJSON), expires)
	if err != nil {
		writeError(w, err)
		return
	}
	s.audit(r, "federation.invite.create", "", map[string]any{"grants": req.Grants})
	// The code appears exactly once, here. Only the secret's digest survives.
	// The name rides along so the joiner sees a household, not a blob — it is a
	// label they can preview and override, never an identity claim.
	name, _ := s.store.GetSetting(store.SettingServerName)
	writeJSON(w, http.StatusOK, map[string]any{
		"invite": invite,
		"code":   fed.InviteCode(url, secret, name, mustEncKey(s)),
	})
}

// handleFedJoinPreview decodes a pasted invite without pairing, so the joiner
// can confirm who and where before committing. Decode-only: no network, no
// secret spent — a garbled or non-FOG paste is a plain 400.
func (s *Server) handleFedJoinPreview(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code string `json:"code"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	inv, err := fed.ParseInvite(req.Code)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"name": inv.Name,
		"url":  inv.URL,
	})
}

// capLabels renders each federation capability as the thing a peer can do with
// it, phrased from the receiving side — the words the impersonation mirror puts
// in the peer's mouth.
var capLabels = map[string]string{
	store.CapFlareIngest:     "receive the error reports this household forwards",
	store.CapFeedbackIngest:  "receive the feedback this household's people write",
	store.CapAppsDirectory:   "see this household's shared apps",
	store.CapAppsIntroduce:   "connect its apps to this household's apps",
	filesfed.CapFilesShare:   "pull this household's shared folders",
	store.CapPeopleDirectory: "see who is in this household — names and handles, never email or what apps they use",
	store.CapPeopleVisit:     "sign this household's people in to its apps as visitors, on this household's word",
	store.CapFixesShare:      "ask for the patches this household made to fix an error, and read their code",
}

// capOrder fixes the sentence order so the mirror reads the same every time.
var capOrder = []string{
	store.CapPeopleDirectory, store.CapPeopleVisit, store.CapAppsDirectory, store.CapAppsIntroduce, filesfed.CapFilesShare,
	store.CapFlareIngest, store.CapFeedbackIngest, store.CapFixesShare,
}

// handleFedPeerMirror answers "what can this peer see, receiving from me?" —
// the impersonation mirror. It renders exactly what our heartbeat sends this
// peer (the granted capabilities and the app directory we publish to them),
// splits the capability registry into what they can and cannot see, and states
// it in the shared consent grammar from the peer's point of view. Read-only:
// it grants nothing and sends nothing, it just shows the operator the other
// side of a grant they already made.
func (s *Server) handleFedPeerMirror(w http.ResponseWriter, r *http.Request) {
	peer, ok := s.peerFromPath(w, r)
	if !ok {
		return
	}
	payload, err := s.fed.PayloadFor(peer)
	if err != nil {
		writeError(w, err)
		return
	}
	granted := map[string]bool{}
	for _, g := range payload.Grants {
		granted[g] = true
	}
	self, _ := s.store.GetSetting(store.SettingServerName)
	if self == "" {
		self = "this household"
	}
	peerName := peer.DisplayName()

	type capView struct {
		Capability string `json:"capability"`
		Label      string `json:"label"`
		Granted    bool   `json:"granted"`
	}
	caps := make([]capView, 0, len(capOrder))
	var sees, hidden []string
	for _, key := range capOrder {
		label := capLabels[key]
		g := granted[key]
		caps = append(caps, capView{Capability: key, Label: label, Granted: g})
		if g {
			sees = append(sees, label)
		} else {
			hidden = append(hidden, label)
		}
	}

	sentence := fed.ImpactSentence(peerName, "what "+self+" federates to it", sees, hidden, "", "")

	writeJSON(w, http.StatusOK, map[string]any{
		"as":           peerName,
		"from":         self,
		"url":          payload.URL,
		"capabilities": caps,
		"directory":    payload.Directory,
		"sentence":     sentence,
	})
}

// ledgerEntry is one boundary crossing: the raw audit row plus the plain
// reading Project K puts in front of a person, and the axis it belongs to.
type ledgerEntry struct {
	store.AuditEntry
	Category string `json:"category"` // "trust" | "discovery" | "sharing"
	Summary  string `json:"summary"`
	// Source names the app a row came from (Project K's cross-app
	// aggregation, app_ledger.go); empty for fog's own rows.
	Source string `json:"source,omitempty"`
}

// ledgerVerbs maps a boundary audit action to its axis and a plain phrase. An
// action absent here still shows (raw), so a new federation verb never goes
// silently missing from the ledger.
var ledgerVerbs = map[string]struct{ cat, phrase string }{
	"federation.pair":             {"trust", "paired"},
	"federation.pair.refused":     {"trust", "refused a pairing that claimed an already-paired household under another key"},
	"federation.unpair":           {"trust", "unpaired"},
	"federation.capability":       {"trust", "changed what a peer may do"},
	"federation.identity.update":  {"trust", "changed this household's address"},
	"federation.url":              {"trust", "corrected a peer's address"},
	"federation.label":            {"trust", "relabelled a peer"},
	"federation.invite.create":    {"discovery", "created an invite"},
	"federation.invite.delete":    {"discovery", "withdrew an invite"},
	"connect.request":             {"discovery", "asked to connect an app to a peer's"},
	"connect.serve":               {"discovery", "connected a peer's app to one here"},
	"files.share.peer":            {"sharing", "shared a folder with a peer"},
	"files.share.peer.update":     {"sharing", "changed a folder share"},
	"files.share.peer.revoke":     {"sharing", "stopped sharing a folder"},
	"files.subscribe":             {"sharing", "subscribed to a peer's folder"},
	"files.subscription.update":   {"sharing", "changed a subscription"},
	"files.contribution":          {"sharing", "received a contribution"},
	"files.contribution.reject":   {"sharing", "rejected a contribution"},
	"files.contribution.withdraw": {"sharing", "withdrew a contribution"},
	"chat.keys.served":            {"sharing", "handed a peer a person's key material"},
	"chat.invite.received":        {"sharing", "a peer invited someone here into a room"},
	"chat.commit":                 {"sharing", "changed a room's membership"},
	"chat.household.cut":          {"sharing", "a household left every room it shared"},
}

// handleFederationLedger answers "who can see what, and what moved" — the
// unified feed of everything that has crossed a federation boundary, newest
// first, optionally narrowed to one peer with ?peer=<name>. One place, one
// vocabulary, drawn from the audit log every federation verb already writes to.
func (s *Server) handleFederationLedger(w http.ResponseWriter, r *http.Request) {
	limit := 100
	if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && n > 0 && n <= 500 {
		limit = n
	}
	// A folder share records the peer by its numeric id, not its name, so
	// resolve the requested name to an id too — otherwise scoping to one peer
	// silently drops every share crossing.
	peer := r.URL.Query().Get("peer")
	peerID := ""
	// Apps know a fog peer by its instance id, so a scope to one peer is
	// carried to them as that.
	peerInstance := ""
	if peer != "" {
		if peers, perr := s.store.ListFedPeers(); perr == nil {
			for _, p := range peers {
				if p.Name == peer || p.DisplayName() == peer {
					peerID = strconv.FormatInt(p.ID, 10)
					peerInstance = p.InstanceID
					break
				}
			}
		}
	}
	rows, err := s.store.FederationLedger(limit, peer, peerID)
	if err != nil {
		writeError(w, err)
		return
	}
	out := make([]ledgerEntry, 0, len(rows))
	for _, e := range rows {
		cat, phrase := "trust", e.Action
		if v, ok := ledgerVerbs[e.Action]; ok {
			cat, phrase = v.cat, v.phrase
		}
		out = append(out, ledgerEntry{AuditEntry: e, Category: cat, Summary: phrase})
	}
	// The apps' own crossings beside fog's — one place, one vocabulary. A
	// peer scope an app cannot resolve (no paired instance matched the
	// name) asks the apps for nothing rather than for everything.
	if peer == "" || peerInstance != "" {
		out = mergeLedger(out, s.appLedgerEntries(r.Context(), peerInstance, limit), limit)
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": out})
}

func (s *Server) handleDeleteFedInvite(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt64(w, r, "id")
	if !ok {
		return
	}
	if err := s.store.DeleteFedInvite(id); err != nil {
		writeError(w, err)
		return
	}
	s.audit(r, "federation.invite.delete", "", nil)
	writeOK(w)
}

func (s *Server) handleFedJoin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code string `json:"code"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	held := map[string]bool{}
	for _, p := range mustList(s.store.ListFedPeers()) {
		held[p.InstanceID] = p.PublicKey != ""
	}
	peer, err := s.fed.Join(r.Context(), req.Code, requestBaseURL(r))
	if errors.Is(err, fed.ErrKeyConflict) || errors.Is(err, fed.ErrPairWithSelf) || errors.Is(err, fed.ErrLegacySelf) || errors.Is(err, fed.ErrLegacyPeer) {
		s.audit(r, "federation.pair.refused", "", map[string]any{"role": "joiner", "reason": err.Error()})
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	// A new peer gets the default grant; one already held keeps exactly the
	// grants its row has.
	refreshed := held[peer.InstanceID]
	if !refreshed {
		if err := s.grantDirectoryByDefault(peer.ID); err != nil {
			writeError(w, err)
			return
		}
	}
	s.audit(r, "federation.pair", peer.Name, map[string]any{"role": "joiner", "refreshed": refreshed})
	s.notifyAppsDirectoryChanged(DirChangePaired)
	writeJSON(w, http.StatusOK, s.fedPeerView(*peer, s.peerFacts()))
}

// mustEncKey is this instance's encryption key for an invite: its identity
// was loaded just above, so it is there.
func mustEncKey(s *Server) string {
	id, err := s.fed.Identity()
	if err != nil {
		return ""
	}
	return id.EncPublicB64()
}

// requestBaseURL reconstructs the address the operator reached this UI at —
// the best available guess for a peer-dialable address when no domain or
// advertised URL is configured. Loopback addresses are useless to a peer
// and yield "".
func requestBaseURL(r *http.Request) string {
	if r.Host == "" {
		return ""
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if ip := net.ParseIP(host); host == "localhost" || (ip != nil && ip.IsLoopback()) {
		return ""
	}
	return requestOrigin(r)
}

// handleUpdateFedPeer relabels or renames a peer and/or reconfigures its
// capability rows. Capabilities arrive as the full desired state for the
// rows named: enabled upserts, disabled deletes.
func (s *Server) handleUpdateFedPeer(w http.ResponseWriter, r *http.Request) {
	peer, ok := s.peerFromPath(w, r)
	if !ok {
		return
	}
	var req struct {
		Name string `json:"name"`
		// Label is a pointer so that "" can mean "clear the label and go
		// back to the advertised name", which a plain string couldn't say
		// without also clearing it on every capability-only request.
		Label *string `json:"label"`
		// URL is the operator's override of the peer's dial address — the
		// repair path when a peer moved networks and its stored address went
		// stale (heartbeats can only refresh it while at least one direction
		// still connects). "" makes the peer dial-in only.
		URL          *string `json:"url"`
		Capabilities []struct {
			Capability string          `json:"capability"`
			Direction  string          `json:"direction"`
			Config     json.RawMessage `json:"config,omitempty"`
			Enabled    bool            `json:"enabled"`
		} `json:"capabilities"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	upd := fed.PeerUpdate{Name: req.Name, Label: req.Label, URL: req.URL}
	for _, c := range req.Capabilities {
		upd.Capabilities = append(upd.Capabilities, fed.CapabilityChange{
			Capability: c.Capability, Direction: c.Direction, Config: string(c.Config), Enabled: c.Enabled,
		})
	}
	res, err := s.fed.UpdatePeer(peer, upd, fed.CapabilityRules{
		Known: func(c string) bool { return fedCapabilities[c] },
		Check: checkCapabilityConfig,
	})
	var invalid *fed.InvalidUpdateError
	if errors.As(err, &invalid) {
		badRequest(w, invalid.Msg)
		return
	}
	if err != nil {
		writeError(w, err)
		return
	}
	updated := res.Peer
	// The audit records name the peer by its stable name as it was, since
	// that is what every other record about it uses.
	if res.LabelChanged {
		s.audit(r, "federation.label", peer.Name, map[string]any{"label": updated.Label})
	}
	if res.URLChanged {
		s.audit(r, "federation.url", peer.Name, map[string]any{"url": updated.URL})
	}
	for _, c := range res.Capabilities {
		if !c.Enabled && c.Capability == filesfed.CapFilesShare && c.Direction == store.DirGrant {
			if err := s.filesFed.GrantWithdrawn(r.Context(), updated); err != nil {
				s.log.Warn("files fed: stopping shares after the grant was withdrawn", "peer", peer.Name, "err", err)
			}
		}
		s.audit(r, "federation.capability", peer.Name, map[string]any{"capability": c.Capability, "direction": c.Direction, "enabled": c.Enabled})
		if c.Direction == store.DirGrant && (c.Capability == store.CapPeopleVisit || c.Capability == store.CapPeopleDirectory) {
			s.recallVisits(updated.ID)
		}
		// Connect's credentials live in the apps that minted them; the grant
		// row only gates new connections. Withdrawing apps.introduce, or
		// narrowing its allow-list, has to reach those too, as unpairing
		// does, or a peer's apps keep every door the grant opened: each app
		// the grant no longer covers is asked to revoke what it minted.
		if c.Direction == store.DirGrant && c.Capability == store.CapAppsIntroduce {
			scope := fed.AppScope{} // withdrawn: covers nothing
			if c.Enabled {
				scope, _ = fed.ParseAppScope(c.Config)
			}
			p := *updated
			s.goSafe("connect grant revoke", func() { s.revokeAppGrantsOutside(s.bgContext(), &p, scope) })
		}
	}
	// A capability change only reaches the peer through a heartbeat
	// exchange, so kick one now rather than waiting out the ticker.
	// Dial-in-only peers (no URL) still pick it up on their next inbound
	// dial: the reply payload is computed fresh. A changed address gets the
	// same kick — the operator fixing a stale URL wants to see it work now.
	if (len(res.Capabilities) > 0 || res.URLChanged) && updated.URL != "" {
		p := *updated
		s.goSafe("federation heartbeat", func() {
			ctx, cancel := context.WithTimeout(s.bgContext(), 30*time.Second)
			defer cancel()
			if err := s.fed.HeartbeatPeer(ctx, &p); err != nil {
				s.log.Debug("fed heartbeat after capability change", "peer", p.Name, "err", err)
			}
		})
	}
	s.notifyAppsDirectoryChanged(DirChangeUpdated)
	writeJSON(w, http.StatusOK, s.fedPeerView(*updated, s.peerFacts()))
}

// checkCapabilityConfig holds the config rules of the capabilities that
// have any, so what is stored is always something enforcement reads exactly
// as the operator meant it — never a shape a reader would have to guess at,
// and so might read as "everything".
func checkCapabilityConfig(c fed.CapabilityChange) error {
	cfg := strings.TrimSpace(c.Config)
	if cfg == "" {
		cfg = "{}"
	}
	strict := func(v any) error {
		dec := json.NewDecoder(strings.NewReader(cfg))
		dec.DisallowUnknownFields()
		if err := dec.Decode(v); err != nil {
			return err
		}
		if dec.More() {
			return errors.New("trailing data")
		}
		return nil
	}
	switch {
	case c.Capability == store.CapFeedbackIngest && c.Direction == store.DirUse:
		var fc struct {
			Mode string `json:"mode"`
		}
		if json.Unmarshal([]byte(cfg), &fc) != nil || !feedback.ValidMode(fc.Mode) {
			return errors.New("sending feedback needs a mode: note or full")
		}
	case c.Capability == store.CapFlareIngest && c.Direction == store.DirUse:
		var fc struct {
			Mode string    `json:"mode"`
			Apps *[]string `json:"apps"`
		}
		if strict(&fc) != nil || (fc.Mode != "redacted" && fc.Mode != "full") {
			return errors.New(`forwarding errors needs {"mode": "redacted" | "full", "apps"?: ["name", …]}`)
		}
		if fc.Apps != nil && len(*fc.Apps) == 0 {
			return errors.New("forwarding errors from no apps is not forwarding: leave apps out for every app, or name some")
		}
	case (c.Capability == store.CapAppsDirectory || c.Capability == store.CapAppsIntroduce) && c.Direction == store.DirGrant:
		if _, err := fed.ParseAppScope(cfg); err != nil {
			return errors.New(c.Capability + ": " + err.Error())
		}
	case (c.Capability == store.CapPeopleDirectory || c.Capability == store.CapPeopleVisit) && c.Direction == store.DirGrant:
		var pc struct {
			People json.RawMessage `json:"people"`
		}
		if strict(&pc) != nil || !validPeopleScope(pc.People) {
			return errors.New(c.Capability + ` needs a people scope: {"people": "members"} for everyone, or {"people": ["handle", …]}`)
		}

	case c.Capability == filesfed.CapFilesShare && c.Direction == store.DirUse:
		var fc struct {
			BandwidthBps *int64 `json:"bandwidthBps"`
		}
		if strict(&fc) != nil || (fc.BandwidthBps != nil && *fc.BandwidthBps < 0) {
			return errors.New(`files.share needs {"bandwidthBps"?: bytes per second}`)
		}
	}
	return nil
}

// validPeopleScope accepts the two people scopes: every member ("members",
// or "all", which older configs say), or a list of handles. A config without
// one says nobody — readers fail closed on it — so it is refused here rather
// than stored as a grant that grants nothing.
func validPeopleScope(raw json.RawMessage) bool {
	if len(raw) == 0 || string(raw) == "null" {
		return false
	}
	var all string
	if json.Unmarshal(raw, &all) == nil {
		return all == "members" || all == "all"
	}
	var list []string
	if json.Unmarshal(raw, &list) != nil {
		return false
	}
	for _, h := range list {
		if strings.TrimSpace(h) == "" {
			return false
		}
	}
	return true
}

// handleRecheckFedPeer dials one peer now and reports what actually came
// back. It exists because the alternative — a button that clears the
// unpaired stamp — would let an operator hide a fact rather than test it.
// This tests it: a peer that has really unpaired us refuses again and keeps
// the stamp, a peer that was mid-restore answers and clears it in the same
// exchange, and a peer that is merely unreachable says so.
func (s *Server) handleRecheckFedPeer(w http.ResponseWriter, r *http.Request) {
	peer, ok := s.peerFromPath(w, r)
	if !ok {
		return
	}
	if peer.URL == "" {
		badRequest(w, "this peer has no address to dial — it only ever reaches us")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	hbErr := s.fed.HeartbeatPeer(ctx, peer)

	// Re-read rather than reusing the pre-dial row: the exchange is what
	// just changed the stamp, in either direction.
	updated, err := s.store.FedPeerByID(peer.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	res := map[string]any{"peer": s.fedPeerView(*updated, s.peerFacts()), "ok": hbErr == nil}
	if hbErr != nil {
		res["unpaired"] = fed.Unpaired(hbErr)
		res["error"] = hbErr.Error()
	}
	writeJSON(w, http.StatusOK, res)
}

// handleUnpairFedPeer ends a federation. Signature access dies with the
// row; error groups the peer relayed cascade away; contracted apps are
// asked (best-effort) to revoke any credentials Connect minted.
func (s *Server) handleUnpairFedPeer(w http.ResponseWriter, r *http.Request) {
	peer, ok := s.peerFromPath(w, r)
	if !ok {
		return
	}
	// Files first, while the channel still exists to say "revoked" and the
	// rows still name the folders to remove. (An app connected to that
	// household's hears through its own connect revocation.)
	s.filesFed.PeerUnpaired(r.Context(), peer)
	// Visits our people are making there end there, said while the channel
	// still exists; the visits its people are making here end with the row
	// (the cascade reaches visitor_sessions, whose trigger tells the apps).
	if err := s.store.RecallVisits(peer.ID, nil); err == nil {
		s.logouts.Run(r.Context())
	}
	if err := s.store.DeleteFedPeer(peer.ID); err != nil {
		writeError(w, err)
		return
	}
	s.kickLogouts()
	s.audit(r, "federation.unpair", peer.Name, nil)
	s.goSafe("federation grant revoke", func() { s.revokeAppGrants(s.bgContext(), peer) })
	s.notifyAppsDirectoryChanged(DirChangeUnpaired)
	writeOK(w)
}
