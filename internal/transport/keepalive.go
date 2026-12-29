package transport

import "time"

// A normal session expires when either of its connections reads nothing for
// Config.Timeout. The lab frontend's gate at C is bound to one session for the
// whole run (normalnode, LabEndpoint), so there silence must not end it: an
// idle client, or one that reads only at C, sends nothing between A and C.
//
// Only a session with FrontendFeatures therefore has PING, on each of its
// connections. The writer sends one whenever it wrote nothing for a third of
// Config.Timeout. The receiver checks its identities as for every frame and
// drops it: it reaches no Authorizer and no owner, and there is no PONG. It says
// that the peer's process runs and the path works, and nothing about readiness,
// receipt or authority. A peer that is gone or frozen still ends the session.

// keepalives reports whether this connection's session has PING.
func (n *NormalCapability) keepalives() bool {
	return n != nil && n.Features == FrontendFeatures
}

// keepaliveFrame reports an acceptable PING of such a session.
func keepaliveFrame(f Frame) bool {
	return f.Kind == Ping && len(f.Body) == 0 && f.Correlation == f.Connection && !f.Binding.Valid()
}

// startKeepalive hands the writer its PING. The reader calls it once, after the
// handshake: before that the peer would refuse the frame.
func (c *Conn) startKeepalive() error {
	if !c.normal.Load().keepalives() {
		return nil
	}
	id := c.endpoint.cfg.Identity
	wire, err := c.encode(Frame{Kind: Ping, Class: c.class, Session: c.session, Connection: c.connection, Source: id.Node, SourceIncarnation: id.Incarnation,
		Destination: c.peer, DestinationIncarnation: c.peerInc, Correlation: c.connection})
	if err != nil {
		return err
	}
	c.idle <- wire
	return nil
}

// keepalive is the writer's own; the zero value never sends.
type keepalive struct {
	wire  []byte
	timer Timer
}

// start waits a third of the time limit from now on.
func (k *keepalive) start(c *Conn, wire []byte) {
	k.stop()
	k.wire, k.timer = wire, c.endpoint.cfg.Clock.NewTimer(c.timeout/3)
}

func (k *keepalive) stop() {
	if k.timer != nil {
		k.timer.Stop()
	}
}

func (k *keepalive) due() <-chan time.Time {
	if k.timer == nil {
		return nil
	}
	return k.timer.C()
}
