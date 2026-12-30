package transport

import (
	"encoding/binary"
	"errors"
	"net"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/compat"
	"git.buetow.org/homelabfs/internal/fsapi"
)

// checkVersion runs on both sides, before the family decoder examines a
// greeting. The ordinary handshake still verifies every envelope and body.
func (c *Conn) checkVersion(b []byte, local Frame) error {
	if len(b) < HeaderSize || string(b[4:8]) != "HFST" || b[15] != 0 || uint32(len(b)) != binary.BigEndian.Uint32(b) {
		return errors.New("invalid greeting envelope")
	}
	f := extractEnvelope(b)
	if err := c.checkGreetingPeer(f, local); err != nil {
		return err
	}
	d := compat.Descriptor{Family: compat.FamilyLegacy, Major: 1}
	if c.endpoint.cfg.Normal && f.Class == Control {
		n := c.normal.Load()
		if n == nil {
			n = c.offer
		}
		if n == nil && c.unready && binary.BigEndian.Uint16(b[8:]) == 3 {
			return errUnready
		}
		if n == nil {
			return errors.New("no local normal version")
		}
		d = compat.Descriptor{Family: compat.FamilyNormal, Major: 3, Features: n.Features}
	}
	err := matchGreeting(d, b)
	var refusal *compat.Refusal
	if hook := c.endpoint.cfg.VersionRefused; hook != nil && errors.As(err, &refusal) {
		hook(*refusal)
	}
	return err
}

// checkGreetingPeer verifies identities, address and pin before classifying
// an unsupported version. local is empty only for the first accepted HELLO.
func (c *Conn) checkGreetingPeer(f, local Frame) error {
	if err := validateFrame(f, MaxMessage); err != nil {
		return err
	}
	e := c.endpoint
	id := e.cfg.Identity
	if f.Kind != Hello && f.Kind != HelloOK || f.Destination != id.Node || f.Binding.Valid() ||
		f.DestinationIncarnation.Valid() && f.DestinationIncarnation != id.Incarnation {
		return errors.New("invalid greeting identity")
	}
	if local.Kind != 0 && (local.Class != f.Class || local.Destination != f.Source || local.Connection != f.Connection || local.Correlation != f.Correlation) {
		return errors.New("greeting does not match connection")
	}
	addr, err := observed(c.raw.RemoteAddr())
	if err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return net.ErrClosed
	}
	if e.revoked[f.Source] {
		return errors.New("revoked peer")
	}
	if err := e.cfg.Registry.CheckPeer(id.Cluster, f.Source, addr.Addr()); err != nil {
		return err
	}
	if inc := e.incarnations[f.Source]; inc.Valid() && inc != f.SourceIncarnation {
		return errors.New("unexpected peer incarnation")
	}
	return nil
}

// matchGreeting requires exact agreement at every layer. The protocol
// major is 16 bits, so compare it before conversion to compat.Family.
func matchGreeting(local compat.Descriptor, b []byte) error {
	major, minor := binary.BigEndian.Uint16(b[8:]), binary.BigEndian.Uint16(b[10:])
	peer := compat.Descriptor{Family: local.Family, Major: major, Minor: minor, Features: local.Features}
	if major != local.Major {
		peer.Family, peer.Features = 0, 0
		if major <= 255 {
			peer.Family = compat.Family(major)
		}
	}
	if _, err := compat.Intersect(local, peer); err != nil {
		return err
	}
	body := b[HeaderSize:]
	size := helloSize
	if local.Family == compat.FamilyNormal {
		size = normalGreetingSize
	}
	if len(body) != size {
		return &compat.Refusal{Local: local, Peer: peer, Reason: compat.Malformed}
	}
	peer.Major, peer.Minor = binary.BigEndian.Uint16(body), binary.BigEndian.Uint16(body[2:])
	if _, err := compat.Intersect(local, peer); err != nil {
		return err
	}
	if local.Family == compat.FamilyLegacy {
		return nil
	}
	peer, err := compat.Parse(local.Family, body[helloSize:])
	if err != nil {
		return &compat.Refusal{Local: local, Reason: compat.Malformed}
	}
	_, err = compat.Intersect(local, peer)
	return err
}

// bindVersionLocked binds the peer's actual descriptor, after identity,
// confirmation and all normal codec checks, before publishing the session.
// A change of local descriptor also requires a fresh endpoint.
func (e *Endpoint) bindVersionLocked(c *Conn, remote Frame, id fsapi.UUID) error {
	d := compat.Descriptor{Family: compat.FamilyLegacy, Major: 1}
	raw := remote.Body[:4]
	if n := c.normal.Load(); n != nil {
		d = compat.Descriptor{Family: compat.FamilyNormal, Major: 3, Features: n.Features}
		raw = remote.Body[helloSize:]
	}
	if e.versions == nil {
		b, err := compat.NewBinder(d)
		if err != nil {
			return err
		}
		e.versions = b
	}
	peer := cluster.Identity{Cluster: e.cfg.Identity.Cluster, Node: c.peer, Incarnation: c.peerInc}
	return e.versions.Negotiate(peer, id, raw)
}

func (e *Endpoint) removeSessionLocked(peer fsapi.UUID) {
	if s := e.sessions[peer]; s != nil && e.versions != nil {
		e.versions.Forget(s.id)
	}
	delete(e.sessions, peer)
}

func (e *Endpoint) clearSessionsLocked() {
	for peer := range e.sessions {
		e.removeSessionLocked(peer)
	}
}
