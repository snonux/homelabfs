package transport

import (
	"context"
	"encoding/binary"
	"fmt"
)

// Normal 3.0 sessions on the live socket (task 135, R11; Transport.md,
// "Normal control carriage"). Only an Endpoint with Config.Normal set speaks
// them; every other Endpoint stays strictly protocol 1.0.
//
// Defaults recorded 2026-12-15 under Paul's standing rule ("always assume
// the default": fail closed, smallest scope):
//   - The control connection's HELLO and HELLO_OK use the 3.0 envelope with
//     the 72-byte runtime greeting carrying the Negotiator's advertised
//     HFSNCAP descriptor; both sides require the peer's descriptor to equal
//     their own (features 3, 7, 15 or 67; none is lowered to another, and 18,
//     that of a takeover session, is refused like an unknown value unless
//     Config.Takeover is set: takeover.go). A
//     normal Endpoint refuses a 1.0 control greeting, and a 1.0 Endpoint
//     refuses the 3.0 one.
//   - Live and bulk connections keep the 1.0 handshake (the codec carries
//     the runtime greeting on the control class only); they bind to a
//     control session that negotiated the capability and carry only 3.0
//     envelopes after it.
//   - Every frame after the handshake is a 3.0 envelope: tag 22 CONTROL and
//     the HFSNREC typed frames, plus tag 23 only with features 67.
//     1.0 PING, CLOSE and ERROR are not sent, except an empty PING with
//     features 67 (keepalive.go).
//   - The handshake binds a normal control session with the Negotiator
//     (Negotiate with the peer's descriptor) once the session is installed:
//     the acceptor before its final HELLO_OK, the dialer before Dial
//     returns and its reader starts. A peer's first stream frame therefore
//     never meets an unbound session, and a refusal fails the handshake.
//     The session's owner may repeat the binding (normalnode's
//     Replication.Open); the Authorizer still gates all stream traffic.

// normalCapability returns the runtime capability the installed Negotiator
// advertises. One without the control feature offers nothing, and neither does
// that of a takeover session: this Endpoint has none.
func (e *Endpoint) normalCapability() (*NormalCapability, error) {
	descriptor, err := e.AdvertiseNormal()
	if err != nil {
		return nil, err
	}
	c, err := DecodeNormalCapability(descriptor)
	if err != nil || !c.controls() || c.takeover() {
		return nil, fmt.Errorf("advertised capability is not the runtime normal capability")
	}
	return &c, nil
}

// offerNormal makes a normal Endpoint's dialled control connection a normal
// one before its HELLO; it fails when the Negotiator offers no runtime
// capability.
func (e *Endpoint) offerNormal(c *Conn, class Class) error {
	if !e.cfg.Normal || class != Control {
		return nil
	}
	n, err := e.normalCapability()
	if err != nil {
		return err
	}
	c.normal.Store(n)
	return nil
}

// encodeHello returns the 1.0 greeting body, or the runtime normal greeting
// when c is set.
func encodeHello(g greeting, c *NormalCapability) ([]byte, error) {
	if c == nil {
		return encodeGreeting(g), nil
	}
	return EncodeNormalGreeting(NormalGreeting{Revision: g.revision, Limits: g.limits, Cluster: g.cluster, Capability: *c})
}

// decodeHello is encodeHello's inverse; a normal greeting must carry c.
func decodeHello(b []byte, c *NormalCapability) (greeting, error) {
	if c == nil {
		return decodeGreeting(b)
	}
	g, err := DecodeNormalGreeting(b)
	if err != nil {
		return greeting{}, err
	}
	if g.Capability != *c {
		return greeting{}, fmt.Errorf("peer normal capability differs")
	}
	return greeting{g.Revision, g.Limits, g.Cluster}, nil
}

// encode returns f's exact envelope in the connection's protocol.
func (c *Conn) encode(f Frame) ([]byte, error) {
	if n := c.normal.Load(); n != nil {
		return EncodeNormalFrame(f, c.limits.Message, *n)
	}
	return Encode(f, c.limits.Message)
}

// check validates f in the connection's protocol without encoding it.
func (c *Conn) check(f Frame) error {
	if n := c.normal.Load(); n != nil {
		return checkNormalFrame(f, c.limits.Message, *n)
	}
	return validateFrame(f, c.limits.Message)
}

// decode reads b in the connection's protocol. An acceptor on a normal
// Endpoint takes the first frame's version: 3.0 makes the connection a
// normal one (only a control greeting may), anything else keeps 1.0.
func (c *Conn) decode(b []byte, limit uint32) (Frame, error) {
	if c.offer != nil && len(b) >= HeaderSize && binary.BigEndian.Uint16(b[8:]) == 3 {
		c.normal.Store(c.offer)
	}
	if c.offerTakeover && takeoverHello(b) {
		c.normal.Store(&takeoverSession)
	}
	c.offer, c.offerTakeover = nil, false
	if n := c.normal.Load(); n != nil {
		return DecodeNormalFrame(b, limit, *n)
	}
	if c.unready && len(b) >= HeaderSize && string(b[4:8]) == "HFST" && binary.BigEndian.Uint16(b[8:]) == 3 {
		if err := c.checkGreetingPeer(extractEnvelope(b), Frame{}); err != nil {
			return Frame{}, err // a wrong claim is an event here too
		}
		return Frame{}, errUnready
	}
	return Decode(b, limit)
}

// NormalDescriptor returns the HFSNCAP descriptor this connection's session
// negotiated, or nil on a 1.0 session.
func (c *Conn) NormalDescriptor() []byte {
	n := c.normal.Load()
	if n == nil {
		return nil
	}
	b, err := EncodeNormalCapability(*n)
	if err != nil {
		return nil
	}
	return b
}

// SendNormal sends one exact 3.0 envelope built by the session's owner. Its
// identities must be this connection's (session, connection, class and both
// launches) and the Authorizer must allow it, as for Send.
func (c *Conn) SendNormal(ctx context.Context, wire []byte) error {
	n := c.normal.Load()
	if n == nil {
		return fmt.Errorf("connection is not a normal 3.0 session")
	}
	f, err := DecodeNormalFrame(wire, c.limits.Message, *n)
	if err != nil {
		return err
	}
	id := c.endpoint.cfg.Identity
	if f.Class != c.class || f.Session != c.session || f.Connection != c.connection || f.Source != id.Node || f.SourceIncarnation != id.Incarnation ||
		f.Destination != c.peer || f.DestinationIncarnation != c.peerInc || !allowedClass(f.Kind, c.class) {
		return fmt.Errorf("normal envelope is not this connection's")
	}
	if err := c.endpoint.authorize(c, f, Outgoing); err != nil {
		return err
	}
	return c.sendFrame(ctx, f)
}

// bindNormal binds an installed normal control session with the Negotiator.
func (e *Endpoint) bindNormal(c *Conn) error {
	if c.class != Control || c.normal.Load() == nil || c.place == placeTakeover {
		return nil
	}
	return e.NegotiateNormal(c, c.NormalDescriptor())
}

// checkNormalGreetingLocked requires a normal Endpoint's control
// connection, and only it, to have negotiated the runtime greeting.
func (e *Endpoint) checkNormalGreetingLocked(c *Conn) error {
	if e.cfg.Normal && (c.class == Control) != (c.normal.Load() != nil) {
		return fmt.Errorf("normal endpoint requires the 3.0 control greeting")
	}
	return nil
}
