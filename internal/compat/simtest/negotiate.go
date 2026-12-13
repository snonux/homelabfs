package simtest

import (
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/compat"
	"git.buetow.org/homelabfs/internal/fsapi"
)

// descriptors is the one descriptor per family each capability offers:
// the 1.0 greeting, normal3 HFSNCAP features 3 and E2 2.0 (emergency-2).
var descriptors = map[compat.Family]compat.Descriptor{
	compat.FamilyLegacy:    {Family: compat.FamilyLegacy, Major: 1},
	compat.FamilyNormal:    {Family: compat.FamilyNormal, Major: 3, Features: 3},
	compat.FamilyEmergency: {Family: compat.FamilyEmergency, Major: 2, Features: 1},
}

// ErrCannotOffer reports a dial in a family the dialer's binary lacks; no
// connection is made.
var ErrCannotOffer = errors.New("m03: dialer cannot offer this family")

// ErrNoSession reports a refused handshake: the connection closed with no
// session.
var ErrNoSession = errors.New("m03: no session")

// Hello overrides one side's descriptor bytes (a misconfigured or rogue
// peer); nil means the node's own descriptor.
type Hello struct {
	Dialer, Acceptor []byte
}

// Dial makes exactly one connection attempt from dialer to acceptor in
// family f. It never redials in another family (Versioning G7 rule 4).
func (w *World) Dial(dialer, acceptor string, f compat.Family) (*Session, error) {
	return w.DialWith(dialer, acceptor, f, Hello{})
}

// DialWith is Dial with optional descriptor overrides.
func (w *World) DialWith(dialer, acceptor string, f compat.Family, h Hello) (*Session, error) {
	d, a := w.Nodes[dialer], w.Nodes[acceptor]
	if !d.Caps.Has(capability(f)) {
		return nil, ErrCannotOffer
	}
	offer, err := helloBytes(f, h.Dialer)
	if err != nil {
		return nil, err
	}
	session := w.uuid()
	if !a.Caps.Has(capability(f)) {
		// The acceptor reads an envelope protocol major it does not decode.
		a.Records = append(a.Records, Record{Node: acceptor, Kind: KindUnsupported, Surface: "HELLO", Peer: dialer,
			Family: f, Major: descriptors[f].Major, Minor: descriptors[f].Minor, Detail: "family not supported"})
		return nil, w.refusedAt(dialer, acceptor, f)
	}
	if err := w.bind(acceptor, dialer, f, session, offer); err != nil {
		return nil, w.refusedAt(dialer, acceptor, f)
	}
	answer, err := helloBytes(f, h.Acceptor)
	if err != nil {
		return nil, err
	}
	if err := w.bind(dialer, acceptor, f, session, answer); err != nil {
		return nil, fmt.Errorf("%w: dialer refused the acceptor's HELLO", ErrNoSession)
	}
	s := &Session{Dialer: dialer, Acceptor: acceptor, Family: f, UUID: session}
	w.Sessions = append(w.Sessions, s)
	return s, nil
}

func helloBytes(f compat.Family, override []byte) ([]byte, error) {
	if override != nil {
		return override, nil
	}
	return compat.Encode(descriptors[f])
}

// refusedAt records the dialer's only observation of a closed connection.
func (w *World) refusedAt(dialer, acceptor string, f compat.Family) error {
	d := w.Nodes[dialer]
	d.Records = append(d.Records, Record{Node: dialer, Kind: KindRefused, Peer: acceptor, Family: f})
	return fmt.Errorf("%w: %s closed the connection", ErrNoSession, acceptor)
}

// bind negotiates peer's HELLO bytes on reader through a compat.Binder and
// records a refusal as made by the reader, with the found version.
func (w *World) bind(reader, peer string, f compat.Family, session fsapi.UUID, hello []byte) error {
	b, err := compat.NewBinder(descriptors[f])
	if err != nil {
		return err
	}
	err = b.Negotiate(w.identityOf(peer), session, hello)
	var r *compat.Refusal
	if errors.As(err, &r) {
		kind := KindUnsupported
		if r.Outcome() == compat.OutcomeCorrupt {
			kind = KindCorrupt
		}
		n := w.Nodes[reader]
		n.Records = append(n.Records, Record{Node: reader, Kind: kind, Surface: "HELLO", Peer: peer, Family: f,
			Major: r.Peer.Major, Minor: r.Peer.Minor, Detail: r.Error()})
	}
	return err
}
