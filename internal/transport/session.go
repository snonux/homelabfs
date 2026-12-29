package transport

import (
	"context"
	"fmt"
	"net"

	"git.buetow.org/homelabfs/internal/fsapi"
)

func (e *Endpoint) handshake(ctx context.Context, c *Conn, peer fsapi.UUID, class Class, dial bool) error {
	e.mu.Lock()
	cfg := e.cfg
	e.mu.Unlock()
	var local, remote Frame
	var err error
	if dial {
		local, err = e.initial(c, peer, class)
		if err != nil {
			return err
		}
		if err = c.sendFrame(ctx, local); err != nil {
			return err
		}
		remote, err = c.readGreeting(ctx, cfg.Limits.Message, local)
		if err != nil {
			return err
		}
	} else {
		remote, err = c.readGreeting(ctx, cfg.Limits.Message, local)
		if err != nil {
			return err
		}
		body, err := encodeHello(greeting{cfg.Registry.Revision(), c.offers(cfg.Limits), cfg.Identity.Cluster}, c.normal.Load())
		if err != nil {
			return err
		}
		local = Frame{Kind: Hello, Class: remote.Class, Connection: remote.Connection, Source: cfg.Identity.Node, SourceIncarnation: cfg.Identity.Incarnation, Destination: remote.Source, DestinationIncarnation: remote.SourceIncarnation, Correlation: remote.Correlation, Session: remote.Session, Body: body}
	}
	if err = e.checkHello(c, local, remote); err != nil {
		return err
	}
	g, err := decodeHello(remote.Body, c.normal.Load())
	if err != nil {
		return refused(err)
	}
	if g.revision != cfg.Registry.Revision() || g.cluster != cfg.Identity.Cluster {
		return refused(fmt.Errorf("registry revision mismatch"))
	}
	negotiated := c.offers(cfg.Limits).lower(g.limits)
	if !dial {
		if err = c.sendFrame(ctx, local); err != nil {
			return err
		}
	}
	var ok Frame
	if dial {
		ok, err = c.readGreeting(ctx, cfg.Limits.Message, local)
		if err != nil {
			return err
		}
		if err = checkOK(local, remote, ok, negotiated, c.normal.Load()); err != nil {
			return refused(err)
		}
	} else {
		sessionID := local.Session
		if local.Class == Control {
			sessionID, err = e.newUUID()
			if err != nil {
				return err
			}
		}
		ok = local
		ok.Kind = HelloOK
		ok.Session = sessionID
		if ok.Body, err = encodeHello(greeting{cfg.Registry.Revision(), negotiated, cfg.Identity.Cluster}, c.normal.Load()); err != nil {
			return err
		}
		if err = c.sendFrame(ctx, ok); err != nil {
			return err
		}
	}
	confirm := ok
	confirm.Source, confirm.SourceIncarnation, confirm.Destination, confirm.DestinationIncarnation = local.Source, local.SourceIncarnation, remote.Source, remote.SourceIncarnation
	if dial {
		if err = c.sendFrame(ctx, confirm); err != nil {
			return err
		}
		final, err := c.readGreeting(ctx, cfg.Limits.Message, local)
		if err != nil {
			return err
		}
		if !sameGreeting(final, ok) {
			return refused(fmt.Errorf("session confirmation mismatch"))
		}
	} else {
		ack, err := c.readGreeting(ctx, cfg.Limits.Message, local)
		if err != nil {
			return err
		}
		expected := ok
		expected.Source, expected.SourceIncarnation, expected.Destination, expected.DestinationIncarnation = remote.Source, remote.SourceIncarnation, local.Source, local.SourceIncarnation
		if !sameGreeting(ack, expected) {
			return refused(fmt.Errorf("session confirmation mismatch"))
		}
	}
	if err = e.install(c, remote, ok.Session, negotiated); err != nil {
		return err
	}
	if err = e.bindNormal(c); err != nil {
		return err
	}
	if !dial {
		if err = c.sendFrame(ctx, ok); err != nil {
			return err
		}
	}
	return e.adoptSessionProtocol(c)
}

// adoptSessionProtocol switches a live or bulk connection to its control
// session's protocol once its 1.0 handshake is complete. On a normal
// Endpoint it fails closed when the control session is gone, was replaced
// or is not a normal one: the connection never stays 1.0 there.
func (e *Endpoint) adoptSessionProtocol(c *Conn) error {
	if c.class == Control {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.sessions[c.peer]
	if s != nil && s.id == c.session {
		c.normal.Store(s.normal)
	}
	if e.cfg.Normal && c.normal.Load() == nil {
		return fmt.Errorf("normal session changed before the connection adopted it")
	}
	return nil
}
func (e *Endpoint) initial(c *Conn, peer fsapi.UUID, class Class) (Frame, error) {
	connection, err := e.newUUID()
	if err != nil {
		return Frame{}, err
	}
	correlation, err := e.newUUID()
	if err != nil {
		return Frame{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	id := e.cfg.Identity
	body, err := encodeHello(greeting{e.cfg.Registry.Revision(), c.offers(e.cfg.Limits), e.cfg.Identity.Cluster}, c.normal.Load())
	if err != nil {
		return Frame{}, err
	}
	f := Frame{Kind: Hello, Class: class, Connection: connection, Source: id.Node, SourceIncarnation: id.Incarnation, Destination: peer, Correlation: correlation, Body: body}
	if class != Control {
		s := e.sessions[peer]
		if s == nil {
			return Frame{}, fmt.Errorf("data connection requires a control session")
		}
		f.Session, f.DestinationIncarnation = s.id, s.peerInc
	}
	return f, nil
}
func (e *Endpoint) checkHello(c *Conn, local, remote Frame) error {
	if remote.Kind != Hello || remote.Class != local.Class || remote.Connection != local.Connection || remote.Correlation != local.Correlation || remote.Destination != local.Source || remote.Source != local.Destination || remote.Session != local.Session || remote.Binding.Valid() {
		return refused(fmt.Errorf("handshake envelope mismatch"))
	}
	if remote.DestinationIncarnation.Valid() && remote.DestinationIncarnation != local.SourceIncarnation {
		return refused(fmt.Errorf("stale destination incarnation"))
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
	if e.revoked[remote.Source] {
		return refused(fmt.Errorf("revoked peer"))
	}
	if err := e.cfg.Registry.CheckPeer(e.cfg.Identity.Cluster, remote.Source, addr.Addr()); err != nil {
		return refused(err)
	}
	if err := e.placeLocked(c); err != nil {
		return err
	}
	if c.place == placeTakeover {
		if local.Session.Valid() {
			return refused(fmt.Errorf("takeover greeting names a session"))
		}
		c.peer, c.peerInc, c.connection, c.class = remote.Source, remote.SourceIncarnation, remote.Connection, remote.Class
		return nil // no pin, no authority and no session of this peer is looked at
	}
	// Claimed host identity is checked independently of the cluster greeting.
	if expected := e.incarnations[remote.Source]; expected.Valid() && expected != remote.SourceIncarnation {
		return refused(fmt.Errorf("unexpected peer incarnation"))
	}
	c.peer, c.peerInc, c.connection, c.class = remote.Source, remote.SourceIncarnation, remote.Connection, remote.Class
	if err := e.checkNormalGreetingLocked(c); err != nil {
		return refused(err)
	}
	if local.Class == Control {
		e.endStoppedLocked(remote.Source)
		if local.Session.Valid() || e.sessions[remote.Source] != nil {
			return fmt.Errorf("duplicate control session")
		}
	} else {
		s := e.sessions[remote.Source]
		if s == nil || s.id != remote.Session || s.peerInc != remote.SourceIncarnation || remote.DestinationIncarnation != local.SourceIncarnation {
			return fmt.Errorf("unbound data session")
		}
	}
	return nil
}
func (e *Endpoint) install(c *Conn, remote Frame, id fsapi.UUID, limits Limits) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || e.revoked[remote.Source] || c.stopped() {
		return fmt.Errorf("session revoked during handshake")
	}
	if c.place == placeTakeover {
		c.session, c.limits = id, limits
		e.installTakeoverLocked(c)
		return nil
	}
	if expected := e.incarnations[remote.Source]; expected.Valid() && expected != remote.SourceIncarnation {
		return refused(fmt.Errorf("peer incarnation expectation changed"))
	}
	e.incarnations[remote.Source] = remote.SourceIncarnation
	// A registry replacement closes every handshake socket before it can install.
	if c.class == Control {
		e.endStoppedLocked(c.peer)
		if e.sessions[c.peer] != nil {
			return fmt.Errorf("duplicate control session")
		}
		if e.cfg.VersionGate {
			if err := e.bindVersionLocked(c, remote, id); err != nil {
				return err
			}
		}
		e.sessions[c.peer] = &session{id, c.peerInc, c, c.normal.Load()}
	} else {
		s := e.sessions[c.peer]
		if s == nil || s.id != id || s.peerInc != c.peerInc {
			return fmt.Errorf("control session changed")
		}
	}
	c.session, c.limits = id, limits
	return nil
}
func checkOK(local, remote, ok Frame, limits Limits, normal *NormalCapability) error {
	expected := remote
	expected.Kind = HelloOK
	expected.Session = ok.Session
	expected.DestinationIncarnation = local.SourceIncarnation
	g, err := decodeHello(ok.Body, normal)
	if err != nil {
		return err
	}
	rg, err := decodeHello(remote.Body, normal)
	if err != nil {
		return err
	}
	if g.cluster != rg.cluster || g.revision != rg.revision || !ok.Session.Valid() || g.limits != limits || (local.Class != Control && ok.Session != local.Session) {
		return fmt.Errorf("session limits or identity mismatch")
	}
	if expected.Body, err = encodeHello(greeting{g.revision, limits, g.cluster}, normal); err != nil {
		return err
	}
	if !sameGreeting(ok, expected) {
		return fmt.Errorf("HELLO_OK mismatch")
	}
	return nil
}
func sameGreeting(a, b Frame) bool {
	return a.Kind == b.Kind && a.Class == b.Class && a.Session == b.Session && a.Connection == b.Connection && a.Source == b.Source && a.SourceIncarnation == b.SourceIncarnation && a.Destination == b.Destination && a.DestinationIncarnation == b.DestinationIncarnation && a.Correlation == b.Correlation && a.Binding == b.Binding && string(a.Body) == string(b.Body)
}
