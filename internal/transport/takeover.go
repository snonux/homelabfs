package transport

// The takeover session (ad5, T6 step 4; docs/spec/Takeover/12-participant-messages.md, "The
// takeover session"), off by default (Config.Takeover). It carries the questions of a
// takeover's controller to a node and the replies, also to and from a node without an
// authority, and to a launch that is not the pinned one. It therefore stands beside the
// normal session: a table of its own by peer and direction, places and limits of its own.
//
// It gives no right and proves nothing. Nobody may read it as a role, as readiness, as the
// revocation of an older launch or as R17's recovery-only handshake. It reads and moves no
// pin (incarnations), and the Authorizer is not asked and hears nothing of it.

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/secevent"
)

// takeoverSession is the one capability of a takeover session.
var takeoverSession = NormalCapability{Journal: 3, Protocol: 3, Control: 3, Recovery: 3, Features: takeoverFeatures}

// takeoverLimits are fixed: one ask or reply at a time, and little beside the 128 MiB that
// the normal connections may have.
var takeoverLimits = Limits{Message: minTakeoverMessage, Queue: 4, Bytes: 2 * minTakeoverMessage, Operations: 4}

// ErrOldSession refuses an ask on a session on which nothing was received for a quarter of
// the read timeout: its reply could come after the end of the session (C18). Nothing was
// sent. The asker opens a new session.
var ErrOldSession = errors.New("takeover session too old for an ask: open a new one")

// takeoverKey is the place of a session: this Endpoint dialled it, or the peer did.
type takeoverKey struct {
	peer    fsapi.UUID
	dialled bool
}

// connPlace is what a connection counts as.
type connPlace uint8

const (
	placeNormal connPlace = iota // in Config.MaxConnections
	placeTakeover
	placeUnknown // accepted with Config.Takeover, its first frame not read yet
)

func (c *Conn) takeoverKey() takeoverKey { return takeoverKey{c.peer, c.dialled} }

// offers are the limits of c's greeting; normal are those of the other sessions.
func (c *Conn) offers(normal Limits) Limits {
	if n := c.normal.Load(); n != nil && n.takeover() {
		return takeoverLimits
	}
	return normal
}

// takeoverHello reports a first frame with the descriptor of a takeover session. It only
// chooses the codec that then checks the whole frame.
func takeoverHello(b []byte) bool {
	if len(b) != HeaderSize+normalGreetingSize || binary.BigEndian.Uint16(b[8:]) != 3 {
		return false
	}
	c, err := DecodeNormalCapability(b[HeaderSize+helloSize:])
	return err == nil && c == takeoverSession
}

// pendingPerSource is maxPendingPerSource, and one more for the takeover session.
func (e *Endpoint) pendingPerSource() int {
	if e.cfg.Takeover {
		return maxPendingPerSource + 1
	}
	return maxPendingPerSource
}

func (e *Endpoint) normalConnsLocked() (n int) {
	for c := range e.conns {
		if c.place == placeNormal {
			n++
		}
	}
	return n
}

// dialPlaceLocked refuses a dial that has no place.
func (e *Endpoint) dialPlaceLocked(peer fsapi.UUID, takeover bool) error {
	if !takeover {
		if e.normalConnsLocked()+e.pendingDials >= e.cfg.MaxConnections {
			return fmt.Errorf("connection capacity")
		}
		return nil
	}
	for attempt := range e.dials {
		if attempt.takeover && attempt.peer == peer {
			return fmt.Errorf("a takeover session with this peer is being opened")
		}
	}
	return nil
}

func (e *Endpoint) endDialLocked(attempt *dialAttempt) {
	delete(e.dials, attempt)
	if !attempt.takeover {
		e.pendingDials--
	}
}

// placeLocked gives an accepted connection its place, now that its first frame is read.
func (e *Endpoint) placeLocked(c *Conn) error {
	if c.place != placeUnknown {
		return nil
	}
	if n := c.normal.Load(); n != nil && n.takeover() {
		c.place = placeTakeover
		return nil
	}
	if e.normalConnsLocked()+e.pendingDials >= e.cfg.MaxConnections {
		return fmt.Errorf("connection capacity")
	}
	c.place = placeNormal
	return nil
}

// installTakeoverLocked puts c in its place. The older session of the same peer and the same
// direction ends; one of the other direction and the normal session do not.
func (e *Endpoint) installTakeoverLocked(c *Conn) {
	if old := e.takeovers[c.takeoverKey()]; old != nil {
		old.stop()
	}
	e.takeovers[c.takeoverKey()] = c
}

// checkStep holds the two rules of the session beside its codec, which lets nothing but the
// step kinds pass: who dialled asks and the other side replies, and no ask goes onto an old
// session. A question for the facts of a node is an ask here, and so is one about a report.
func (c *Conn) checkStep(f Frame, d Direction) error {
	control, err := record.DecodeControl(f.Body)
	if err != nil || f.Kind != NormalControl {
		return fmt.Errorf("not a message of a takeover session")
	}
	ask := false
	switch control.Payload.(type) {
	case record.StepAsk, record.TakeoverQuestion, record.ReportAsk:
		ask = true
	}
	if outgoing := d == Outgoing; ask != (c.dialled == outgoing) {
		return fmt.Errorf("takeover session: an ask goes the way of the dial and a reply back")
	}
	if ask && d == Outgoing && c.endpoint.cfg.Clock.Now().Sub(*c.lastRead.Load()) > c.timeout/4 {
		return ErrOldSession
	}
	return nil
}

// tellsOfTakeover emits the event for a message that ends a takeover session here, before whoever serves it can
// see it (C82). A normal session has none, as before.
func (e *Endpoint) tellsOfTakeover(c *Conn, k Kind) {
	if c.place == placeTakeover {
		e.cfg.SecurityEvents.Emit(e.securityEvent(secevent.TransportStreamDenied, c, k, Incoming))
	}
}

// TakeoverSession is an open takeover session. It is no Conn, so that nothing which opens
// normal sessions can take it.
type TakeoverSession struct{ c *Conn }

// DialTakeover opens one to an approved address of peer, whatever launch answers there. It
// takes the place of the one that this Endpoint dialled to the peer before.
func (e *Endpoint) DialTakeover(ctx context.Context, peer fsapi.UUID, remote netip.AddrPort) (*TakeoverSession, error) {
	if !e.cfg.Takeover {
		return nil, fmt.Errorf("takeover sessions are off")
	}
	c, err := e.dial(ctx, peer, remote, Control, true)
	if err != nil {
		return nil, err
	}
	return &TakeoverSession{c}, nil
}

// AcceptTakeover returns the next takeover session that a peer dialled. Accept never does.
func (e *Endpoint) AcceptTakeover(ctx context.Context) (*TakeoverSession, error) {
	c, err := e.next(ctx, e.takeoversIn)
	if err != nil {
		return nil, err
	}
	return &TakeoverSession{c}, nil
}

// Info names the launch at the other end, which the peer's greeting claims. That it is
// here says nothing of any other launch.
func (s *TakeoverSession) Info() Info { return s.c.Info() }

// Done is closed when the session has ended.
func (s *TakeoverSession) Done() <-chan struct{} { return s.c.done }

// Send sends one message; its header gets the session and the two launches. A nil error
// means that it was written to the socket, nothing more.
func (s *TakeoverSession) Send(ctx context.Context, authority record.Hash, closure record.UUID, payload any) error {
	id, c := s.c.endpoint.cfg.Identity, s.c
	body, err := record.EncodeControl(record.NormalControl{Header: record.ControlHeader{Authority: authority, Closure: closure, Session: c.session,
		Sender: record.Launch{Node: id.Node, Incarnation: id.Incarnation}, Receiver: record.Launch{Node: c.peer, Incarnation: c.peerInc}}, Payload: payload})
	if err != nil {
		return err
	}
	correlation, err := c.endpoint.newUUID()
	if err != nil {
		return err
	}
	return c.Send(ctx, NormalControl, closure, correlation, body)
}

// Receive returns the next message. The codec has checked it, and that its header is this
// session's; what it says is for the caller to check (record.CheckStepReply for a reply).
func (s *TakeoverSession) Receive(ctx context.Context) (record.NormalControl, error) {
	f, err := s.c.Receive(ctx)
	if err != nil {
		return record.NormalControl{}, err
	}
	return record.DecodeControl(f.Body)
}

// Close ends the session and nothing else.
func (s *TakeoverSession) Close() error { return s.c.Close() }
