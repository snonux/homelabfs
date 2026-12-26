package compat

import (
	"bytes"
	"errors"
	"sync"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
)

// MaxBindings bounds live session bindings plus retired peer incarnations, so
// a Binder never grows without limit (the transport Authorizer contract).
const MaxBindings = 4096

// Binder is one implementation of the transport.Negotiator hook
// (Advertise/Negotiate, internal/transport/endpoint.go). It binds an exactly
// negotiated descriptor to one (peer identity, peer incarnation, session UUID)
// triple (Versioning "Per-connection readiness binding"). It grants no
// readiness and imports no predecessor state. Compose it with an Authorizer
// (struct embedding) to install it on an Endpoint; the Endpoint default and
// the live greeting are unchanged. Safe for concurrent use; never blocks on
// I/O.
type Binder struct {
	local  Descriptor
	advert []byte

	mu    sync.Mutex
	bound map[fsapi.UUID]binding
	// current is not counted in MaxBindings: it has one entry per
	// authenticated registry node, which the static registry bounds.
	current map[fsapi.UUID]fsapi.UUID // node -> last bound incarnation
	// retired never shrinks and counts toward MaxBindings, so after about
	// 4096 peer restarts in one process every new binding fails closed with
	// ErrBindingLimit. A future step may prune against the registry's expected
	// incarnation (Versioning EM08 decision 7).
	retired map[cluster.Identity]bool // replaced incarnations
}

type binding struct {
	peer       cluster.Identity
	descriptor Descriptor
	raw        []byte
}

// NewBinder returns a Binder for one supported local descriptor: the version
// of the unit its sessions serve (Versioning rules 4 and 6).
func NewBinder(local Descriptor) (*Binder, error) {
	advert, err := Encode(local)
	if err != nil {
		return nil, err
	}
	return &Binder{local: local, advert: advert, bound: map[fsapi.UUID]binding{},
		current: map[fsapi.UUID]fsapi.UUID{}, retired: map[cluster.Identity]bool{}}, nil
}

// Advertise returns a copy of the exact local descriptor bytes.
func (b *Binder) Advertise() ([]byte, error) { return bytes.Clone(b.advert), nil }

// Negotiate parses the peer descriptor in the local family, requires the exact
// intersection, and binds it to session. Identical renegotiation of a bound
// session is idempotent; any other change of a bound session is ErrRebind
// (Versioning rule 5). A new incarnation of a node drops every binding of its
// previous incarnation, which can never bind again.
func (b *Binder) Negotiate(peer cluster.Identity, session fsapi.UUID, descriptor []byte) error {
	if !peer.Cluster.Valid() || !peer.Node.Valid() || !peer.Incarnation.Valid() || !session.Valid() {
		return ErrIdentity
	}
	d, err := Parse(b.local.Family, descriptor)
	if err != nil {
		var r *Refusal
		if errors.As(err, &r) {
			r.Local = b.local
		}
		return err
	}
	if _, err := Intersect(b.local, d); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.bindLocked(peer, session, d, descriptor)
}

func (b *Binder) bindLocked(peer cluster.Identity, session fsapi.UUID, d Descriptor, raw []byte) error {
	if old, ok := b.bound[session]; ok {
		if old.peer == peer && bytes.Equal(old.raw, raw) {
			return nil
		}
		return ErrRebind
	}
	if b.retired[peer] {
		return ErrStaleIncarnation
	}
	prev, seen := b.current[peer.Node]
	replacing := seen && prev != peer.Incarnation
	if len(b.bound)+len(b.retired)+btoi(replacing) >= MaxBindings {
		return ErrBindingLimit
	}
	if replacing {
		b.retireLocked(cluster.Identity{Cluster: peer.Cluster, Node: peer.Node, Incarnation: prev})
	}
	b.current[peer.Node] = peer.Incarnation
	b.bound[session] = binding{peer, d, bytes.Clone(raw)}
	return nil
}

// retireLocked drops every binding of old and bars it from binding again.
func (b *Binder) retireLocked(old cluster.Identity) {
	for s, v := range b.bound {
		if v.peer.Node == old.Node && v.peer.Incarnation == old.Incarnation {
			delete(b.bound, s)
		}
	}
	b.retired[old] = true
}

// Bound returns the descriptor bound to session only for the exact peer.
func (b *Binder) Bound(peer cluster.Identity, session fsapi.UUID) (Descriptor, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	v, ok := b.bound[session]
	if !ok || v.peer != peer {
		return Descriptor{}, false
	}
	return v.descriptor, true
}

// Forget clears one session's binding at session end (disconnect, Revoke,
// registry replacement, ExpectIncarnation). The next session of that peer
// negotiates from nothing.
func (b *Binder) Forget(session fsapi.UUID) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.bound, session)
}

func btoi(v bool) int {
	if v {
		return 1
	}
	return 0
}
