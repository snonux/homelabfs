// Package authz implements the normal-role transport.Authorizer (R03). It
// admits normal 3.0 traffic only under an installed record.NormalAuthority and
// distinguishes the origin, the sequencer A, the designated memory recipient
// (M=A for O!=A, M=B for O=A) and the historical forwarder. Any O in the
// admitted set S may originate, including nodes outside replica placement R.
//
// Each session binds both live incarnations at capability negotiation. A node
// renegotiating with a new incarnation makes its old lifetime known-stale; any
// frame naming a stale incarnation is rejected. Readiness belongs to exactly one
// session and is never carried to a successor. Without installed authority,
// everything is denied. Check is bounded, nonblocking and side-effect free;
// state changes only through Install, Negotiate, Declare, MarkReady and Drop.
package authz

import (
	"bytes"
	"fmt"
	"slices"
	"sync"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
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
// records plus normal control (features 3).
var runtimeCapability = transport.NormalCapability{Journal: 3, Protocol: 3, Control: 3, Recovery: 3, Features: 3}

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
}

// Authorizer is a concurrency-safe normal-role transport.Authorizer and
// transport.Negotiator for one local daemon lifetime.
type Authorizer struct {
	mu       sync.Mutex
	local    record.Launch
	auth     *installed
	sessions map[fsapi.UUID]*binding
	current  map[fsapi.UUID]fsapi.UUID // node -> incarnation bound last
	stale    map[record.Launch]bool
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
	return &Authorizer{local: local, sessions: map[fsapi.UUID]*binding{}, current: map[fsapi.UUID]fsapi.UUID{}, stale: map[record.Launch]bool{}}, nil
}

// Install replaces the installed authority after canonical validation. Every
// session binding is dropped: sessions renegotiate under the new authority.
// Known-stale incarnations stay stale.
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
	a.auth = &installed{auth, h}
	a.sessions = map[fsapi.UUID]*binding{}
	return nil
}

// Permitted returns the roles the installed authority allows a launch. Nodes
// outside S get none. A and B are bound to their installed incarnations; any
// other lifetime of those nodes gets none.
func (a *Authorizer) Permitted(l record.Launch) Role {
	a.mu.Lock()
	defer a.mu.Unlock()
	return permitted(a.auth, l)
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

// Advertise returns the exact runtime HFSNCAP descriptor (features 3). Without
// installed authority nothing is offered.
func (a *Authorizer) Advertise() ([]byte, error) {
	a.mu.Lock()
	ok := a.auth != nil
	a.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("no installed normal authority")
	}
	return transport.EncodeNormalCapability(runtimeCapability)
}

// Negotiate requires the exact runtime descriptor and binds session to both
// live incarnations. A new incarnation of a node marks its previous one stale;
// any earlier session of that node is dropped, so readiness is never imported.
func (a *Authorizer) Negotiate(peer cluster.Identity, session fsapi.UUID, descriptor []byte) error {
	want, err := transport.EncodeNormalCapability(runtimeCapability)
	if err != nil {
		return err
	}
	if !bytes.Equal(descriptor, want) {
		return fmt.Errorf("peer lacks the runtime normal capability")
	}
	l := record.Launch{Node: peer.Node, Incarnation: peer.Incarnation}
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case a.auth == nil:
		return fmt.Errorf("no installed normal authority")
	case peer.Cluster != a.auth.authority.Cluster || !session.Valid():
		return fmt.Errorf("foreign cluster or invalid session")
	case a.stale[l] || a.stale[a.local]:
		return fmt.Errorf("stale incarnation")
	case permitted(a.auth, a.local) == 0 || permitted(a.auth, l) == 0 || l.Node == a.local.Node:
		return fmt.Errorf("launch not admitted by installed authority")
	case a.sessions[session] != nil:
		return fmt.Errorf("session already bound")
	}
	if inc, ok := a.current[l.Node]; ok && inc != l.Incarnation {
		a.stale[record.Launch{Node: l.Node, Incarnation: inc}] = true
	}
	for id, b := range a.sessions {
		if b.peer.Node == l.Node {
			delete(a.sessions, id)
		}
	}
	a.current[l.Node] = l.Incarnation
	a.sessions[session] = &binding{peer: l}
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
	if local == 0 || peer == 0 || local&^permitted(a.auth, a.local) != 0 || peer&^permitted(a.auth, b.peer) != 0 {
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
	b.ready = true
	return nil
}

// Drop unbinds a closed or revoked session.
func (a *Authorizer) Drop(session fsapi.UUID) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.sessions, session)
}
