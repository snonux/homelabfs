// Package authz implements the normal-role transport.Authorizer (R03). It
// admits normal 3.0 traffic only under an installed record.NormalAuthority and
// distinguishes the origin, the sequencer A, the designated memory recipient
// (M=A for O!=A, M=B for O=A) and the historical forwarder. Any O in the
// admitted set S may originate, including nodes outside replica placement R.
//
// Each node has exactly one expected incarnation, and it is only ever
// installed explicitly: A and B by the installed authority, every other node in
// S by ExpectIncarnation (called by node wiring, R11, or recovery, R19). An
// optional durable promise floor (RC07, SetPromiseFloor) closes an authority
// below it for every launch, after any ExpectIncarnation. Arrival
// order never installs or replaces one. Any other incarnation is stale or not
// yet installed: it cannot negotiate and every frame naming it is rejected.
// Each session binds both live incarnations at negotiation. Readiness belongs to
// exactly one session and is never carried to a successor. Without installed
// authority, everything is denied. Check is bounded, nonblocking and side-effect
// free apart from the optional security-event hook (EM22, SetEventHook), which
// sees each denial and never changes a decision; state changes only through
// Install, ExpectIncarnation, Negotiate, Declare, MarkReady and Drop.
package authz

import (
	"bytes"
	"fmt"
	"slices"
	"sync"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/secevent"
	"git.buetow.org/homelabfs/internal/transport"
)

// Role is the SessionManifest roles bitset.
type Role uint8

const (
	Origin Role = 1 << iota
	Sequencer
	Memory
	Forwarder
	Reader
)

// runtimeCapability is the only descriptor advertised and required: normal
// records plus normal control (features 3). After AdmitTransactionRequests it
// is transactionCapability instead (features 7), after AdmitOneOrder
// orderCapability (features 15).
var (
	runtimeCapability     = transport.NormalCapability{Journal: 3, Protocol: 3, Control: 3, Recovery: 3, Features: 3}
	transactionCapability = transport.NormalCapability{Journal: 3, Protocol: 3, Control: 3, Recovery: 3, Features: 7}
	orderCapability       = transport.NormalCapability{Journal: 3, Protocol: 3, Control: 3, Recovery: 3, Features: 15}
)

type installed struct {
	authority record.NormalAuthority
	hash      record.Hash
}

// binding is one negotiated session. Declared roles are empty until both
// manifests are verified; ready is set only by MarkReady on this session.
type binding struct {
	peer                  record.Launch
	localRoles, peerRoles Role
	declared, ready       bool
	transactions          bool // negotiated with the transaction feature
	order                 bool // negotiated with the one order's
	frontend              bool // negotiated with the uncached lab frontend
}

// Authorizer is a concurrency-safe normal-role transport.Authorizer and
// transport.Negotiator for one local daemon lifetime.
type Authorizer struct {
	mu       sync.Mutex
	local    record.Launch
	auth     *installed
	sessions map[fsapi.UUID]*binding
	// expected holds the installed incarnation of each node in S other than
	// A, B and the local node; at most one entry per node in S.
	expected map[fsapi.UUID]fsapi.UUID
	// floor is the durable promise floor (RC07), or nil before RC07 wiring.
	floor PromiseFloor
	// events receives one bounded event per denial; nil discards them.
	events secevent.Hook
	// formation admits FormationVote frames (W1, z45); false by default.
	formation bool
	// snapshots admits the snapshot barrier's asks and answers between A and
	// B (task bb5); false by default.
	snapshots bool
	// barriers admits remote client sync under A as memory recipient.
	barriers bool
	// A replacement session of the same launch may never carry an earlier queued
	// call. A restart's successor is another launch, and admitted only by a seal.
	frontend      bool
	boundFrontend record.Launch
	goesOn        bool // AdmitLabTakeover
	partnerToo    bool // AdmitLabPartner
	// placement admits outgoing PlacementSummary and all PlacementAck frames
	// (W6, q15); false by default.
	placement bool
	// transactions offers and requires the transaction kinds (r15); false by
	// default.
	transactions bool
	// order offers and requires those of the one order (r15 4d-2); false by default.
	order bool
}

var _ interface {
	transport.Authorizer
	transport.Negotiator
} = (*Authorizer)(nil)

// New returns an Authorizer for the local launch with no installed authority;
// it denies all traffic until Install.
func New(local record.Launch) (*Authorizer, error) {
	if !local.Node.Valid() || !local.Incarnation.Valid() {
		return nil, fmt.Errorf("invalid local launch")
	}
	return &Authorizer{local: local, sessions: map[fsapi.UUID]*binding{}, expected: map[fsapi.UUID]fsapi.UUID{}}, nil
}

// AdmitFormationVotes lets FormationVote frames pass Check (W1, z45). Only a
// lifetime with first-start formation configured (readiness gating) calls it;
// without it every vote is denied, in both directions. It cannot be undone.
func (a *Authorizer) AdmitFormationVotes() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.formation = true
}

// AdmitSnapshotRecords lets the snapshot barrier's asks from A and answers
// from B pass Check (task bb5). Only a lifetime with the snapshot gate calls
// it; without it both are denied, in both directions. It cannot be undone.
func (a *Authorizer) AdmitSnapshotRecords() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.snapshots = true
}

// AdmitClientBarriers enables all-origin sync between a remote origin
// and its sequencer for this lifetime. Both peers must opt in.
func (a *Authorizer) AdmitClientBarriers() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.barriers = true
}

// AdmitPlacementSummaries lets a lifetime send PlacementSummary frames and
// send and take PlacementAck frames (W6, q15). Only one that exchanges them
// calls it. An incoming summary that keeps the rules passes without it, so
// that its receiver can drop it and keep the session. It cannot be undone.
func (a *Authorizer) AdmitPlacementSummaries() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.placement = true
}

// AdmitTransactionRequests offers the transaction control kinds in every later
// HELLO and requires them of the peer (r15). It says that this node knows the
// kinds, not that it serves them. No daemon calls it: a node that does has no
// session with one that does not, because a capability is never lowered
// (Versioning rule 3). It cannot be undone.
func (a *Authorizer) AdmitTransactionRequests() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.transactions = true
}

// AdmitOneOrder offers and requires, beside the transaction kinds, the two by
// which A and B keep one order, and phase grants (r15 4d-2). A node with
// transactions calls it (normalnode, run_key.go). It cannot be undone.
func (a *Authorizer) AdmitOneOrder() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.transactions, a.order = true, true
}

func (a *Authorizer) capabilityLocked() transport.NormalCapability {
	if a.frontend {
		c := runtimeCapability
		if c.Features = transport.FrontendFeatures; a.order {
			c.Features = transport.OrderFrontendFeatures
		}
		return c
	}
	if a.order {
		return orderCapability
	}
	if a.transactions {
		return transactionCapability
	}
	return runtimeCapability
}

// Install replaces the installed authority after canonical validation. Every
// session binding is dropped: sessions renegotiate under the new authority.
// Expectations for nodes that left S, or that are now A or B, are pruned.
func (a *Authorizer) Install(auth record.NormalAuthority) error {
	b, err := record.EncodeNormalAuthority(auth)
	if err != nil {
		return err
	}
	auth, err = record.DecodeNormalAuthority(b) // owned copy
	if err != nil {
		return err
	}
	h, err := record.NormalAuthorityHash(auth)
	if err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.closedLocked(auth); err != nil {
		return err
	}
	if a.frontend && (a.boundFrontend.Node.Valid() && !a.goesOn || len(auth.Admitted) != 3 || len(auth.Volumes) != 1 ||
		!slices.Equal(auth.Admitted, auth.Volumes[0].Replicas)) {
		return fmt.Errorf("lab frontend requires one fresh authority with three replicas")
	}
	a.auth = &installed{auth, h}
	a.sessions = map[fsapi.UUID]*binding{}
	for node := range a.expected {
		if !slices.Contains(auth.Admitted, node) || node == auth.Sequencer.Node || node == auth.OwnerPartner.Node || node == a.local.Node {
			delete(a.expected, node)
		}
	}
	return nil
}

// Uninstall removes the installed authority, every session binding and every
// installed expectation: the Authorizer denies all traffic again, as after
// New, until the next Install. Node wiring (R11) calls it when an install
// fails after this Authorizer would otherwise hold the new authority.
func (a *Authorizer) Uninstall() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.auth = nil
	a.sessions = map[fsapi.UUID]*binding{}
	a.expected = map[fsapi.UUID]fsapi.UUID{}
}

// Permitted returns the roles of a launch: none unless it is the installed
// expected incarnation of its node (see Expected) and permitted by authority.
func (a *Authorizer) Permitted(l record.Launch) Role {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.admitted(l)
}

// ExpectIncarnation installs the expected incarnation of a node in S other
// than A, B (bound by the authority) and the local node. It is the only way a
// changed incarnation becomes acceptable. The previous lifetime becomes stale
// and its sessions are dropped. It does not fence that lifetime or certify
// retention; the caller must have reconciled it (Replication-protocol.md).
func (a *Authorizer) ExpectIncarnation(l record.Launch) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.auth == nil {
		return fmt.Errorf("no installed normal authority")
	}
	auth := a.auth.authority
	if err := a.closedLocked(auth); err != nil {
		return err
	}
	if !l.Incarnation.Valid() || !slices.Contains(auth.Admitted, l.Node) || l.Node == auth.Sequencer.Node || l.Node == auth.OwnerPartner.Node || l.Node == a.local.Node {
		return fmt.Errorf("incarnation expectation outside this authorizer's scope")
	}
	if a.expected[l.Node] != l.Incarnation {
		a.dropNodeLocked(l.Node)
	}
	a.expected[l.Node] = l.Incarnation
	return nil
}

// Expected returns the installed expected launch of a node, if any.
func (a *Authorizer) Expected(node fsapi.UUID) (record.Launch, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.expectedLocked(node)
}

func (a *Authorizer) expectedLocked(node fsapi.UUID) (record.Launch, bool) {
	switch {
	case a.auth == nil:
		return record.Launch{}, false
	case node == a.local.Node:
		return a.local, true
	case node == a.auth.authority.Sequencer.Node:
		return a.auth.authority.Sequencer, true
	case node == a.auth.authority.OwnerPartner.Node:
		return a.auth.authority.OwnerPartner, true
	}
	inc, ok := a.expected[node]
	return record.Launch{Node: node, Incarnation: inc}, ok
}

// admitted is permitted() restricted to the installed expected incarnation
// of an authority the promise floor has not closed.
func (a *Authorizer) admitted(l record.Launch) Role {
	if want, ok := a.expectedLocked(l.Node); !ok || want != l || a.closedLocked(a.auth.authority) != nil {
		return 0
	}
	return permitted(a.auth, l)
}

func (a *Authorizer) dropNodeLocked(node fsapi.UUID) {
	for id, b := range a.sessions {
		if b.peer.Node == node {
			delete(a.sessions, id)
		}
	}
}

func (a *Authorizer) expectations() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.expected)
}

func permitted(in *installed, l record.Launch) Role {
	if in == nil || !slices.Contains(in.authority.Admitted, l.Node) || !l.Incarnation.Valid() {
		return 0
	}
	s, b := in.authority.Sequencer, in.authority.OwnerPartner
	if l.Node == s.Node && l != s || l.Node == b.Node && l != b {
		return 0
	}
	roles := Origin | Forwarder | Reader
	if l == s {
		roles |= Sequencer | Memory
	}
	if l == b {
		roles |= Memory
	}
	return roles
}

// memoryFor names the designated memory recipient of origin o.
func memoryFor(in *installed, o record.Launch) record.Launch {
	if o == in.authority.Sequencer {
		return in.authority.OwnerPartner
	}
	return in.authority.Sequencer
}

// Advertise returns the exact runtime HFSNCAP descriptor (features 3, or 7
// or 15 for transactions, or 67 in the lab, 79 with both). Without installed authority nothing is
// offered.
func (a *Authorizer) Advertise() ([]byte, error) {
	a.mu.Lock()
	ok, c := a.auth != nil && a.closedLocked(a.auth.authority) == nil, a.capabilityLocked()
	a.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("no installed normal authority")
	}
	return transport.EncodeNormalCapability(c)
}

// SetEventHook installs the optional security-event hook (EM22). Nil, the
// default, discards events. The hook is called outside the Authorizer lock.
func (a *Authorizer) SetEventHook(h secevent.Hook) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.events = h
}

// emit reports one denial. Events carry the peer's own cluster claim and, when
// the installed authority covers exactly one volume, that volume; never frame
// contents or error text.
func (a *Authorizer) emit(r secevent.Reason, peer cluster.Identity, k transport.Kind, d transport.Direction) {
	a.mu.Lock()
	h := a.events
	var volume fsapi.UUID
	if a.auth != nil && len(a.auth.authority.Volumes) == 1 {
		volume = a.auth.authority.Volumes[0].Volume
	}
	a.mu.Unlock()
	h.Emit(secevent.Event{Reason: r, Cluster: peer.Cluster, Peer: peer.Node, PeerIncarnation: peer.Incarnation, Volume: volume, Kind: uint16(k), Direction: uint8(d)})
}

// Negotiate requires the exact runtime descriptor and binds session to both
// live incarnations. Only the installed expected incarnation may negotiate; a
// late or unknown lifetime is refused and changes nothing. Any earlier session
// of the same node is dropped, so readiness is never imported. The same launch
// may repeat the negotiation of a session it bound and has not declared (the
// socket handshake binds it, then the session's owner opens it, task 135);
// that changes nothing.
func (a *Authorizer) Negotiate(peer cluster.Identity, session fsapi.UUID, descriptor []byte) error {
	err := a.negotiate(peer, session, descriptor)
	if err != nil {
		a.emit(secevent.AuthzNegotiationRefused, peer, 0, 0)
	}
	return err
}

func (a *Authorizer) negotiate(peer cluster.Identity, session fsapi.UUID, descriptor []byte) error {
	l := record.Launch{Node: peer.Node, Incarnation: peer.Incarnation}
	a.mu.Lock()
	defer a.mu.Unlock()
	want, err := transport.EncodeNormalCapability(a.capabilityLocked())
	if err != nil {
		return err
	}
	if !bytes.Equal(descriptor, want) {
		return fmt.Errorf("peer lacks the runtime normal capability")
	}
	switch {
	case a.auth == nil:
		return fmt.Errorf("no installed normal authority")
	case peer.Cluster != a.auth.authority.Cluster || !session.Valid():
		return fmt.Errorf("foreign cluster or invalid session")
	case a.boundFrontend == l && !a.goesOn || a.frontend && a.transactions && !a.order:
		return fmt.Errorf("lab frontend has no replacement session or transaction mode")
	case a.admitted(a.local) == 0 || l.Node == a.local.Node:
		return fmt.Errorf("local launch not admitted by installed authority")
	case a.admitted(l) == 0:
		return fmt.Errorf("incarnation is stale or not installed")
	case a.sessions[session] != nil && (a.sessions[session].peer != l || a.sessions[session].declared):
		return fmt.Errorf("session already bound")
	case a.sessions[session] != nil:
		return nil // the same launch repeats an undeclared session's binding
	}
	a.dropNodeLocked(l.Node)
	a.sessions[session] = &binding{peer: l, transactions: a.transactions, order: a.order, frontend: a.frontend}
	return nil
}

// Declare records both verified manifests' roles for a bound session. Each set
// must be nonzero and permitted for its launch. A new declaration clears READY.
func (a *Authorizer) Declare(session fsapi.UUID, local, peer Role) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	b := a.sessions[session]
	if b == nil || a.auth == nil {
		return fmt.Errorf("session not bound")
	}
	if local == 0 || peer == 0 || local&^a.admitted(a.local) != 0 || peer&^a.admitted(b.peer) != 0 {
		return fmt.Errorf("declared roles not permitted")
	}
	b.localRoles, b.peerRoles, b.declared, b.ready = local, peer, true, false
	return nil
}

// MarkReady records that both matching READYs arrived on this session. The
// caller verifies them (record.CheckSessionReady); this only gates traffic.
func (a *Authorizer) MarkReady(session fsapi.UUID) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	b := a.sessions[session]
	if b == nil || !b.declared {
		return fmt.Errorf("session has no declared manifests")
	}
	if b.frontend && frontendPair(a.auth.authority, a.local, b.peer) {
		a.boundFrontend = b.peer
	}
	b.ready = true
	return nil
}

// Ready reports whether MarkReady marked the session, and nobody dropped it since.
func (a *Authorizer) Ready(session fsapi.UUID) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	b := a.sessions[session]
	return b != nil && b.ready
}

// Drop unbinds a closed or revoked session.
func (a *Authorizer) Drop(session fsapi.UUID) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.sessions, session)
}
