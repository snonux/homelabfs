package normalnode

import (
	"context"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

// Outbound half of the SessionCarrier: the Carrier interface the Machine,
// PublishedLog and origin send through. Nothing here calls Replication.

var _ Carrier = (*SessionCarrier)(nil)

// Reply sends A's REQUEST reply to O.
func (s *SessionCarrier) Reply(ctx context.Context, to record.Launch, r record.RequestReply) error {
	l, err := s.link(to)
	if err != nil {
		return err
	}
	raw, err := record.EncodeControl(record.NormalControl{Header: l.header, Payload: r})
	if err != nil {
		return err
	}
	return s.sendOrEnd(ctx, l, transport.NormalControl, raw)
}

// Grant sends A's grant frame to its origin.
func (s *SessionCarrier) Grant(ctx context.Context, to record.Launch, frame []byte) error {
	l, err := s.link(to)
	if err != nil {
		return err
	}
	return s.sendOrEnd(ctx, l, transport.Data, slices.Clone(frame))
}

// sendOrEnd sends a live message that A's dispatch made. When that fails it ends
// the session, on the worker: the message is lost, and its receiver would wait
// for ever on a session that lives. The step that made the message is often that
// of another node, so its caller cannot do this (closure.pump).
func (s *SessionCarrier) sendOrEnd(ctx context.Context, l carrierLink, kind transport.Kind, body []byte) error {
	err := s.send(ctx, l, kind, transport.Live, body)
	if err != nil {
		s.mu.Lock()
		s.lastErr = err
		s.closing = append(s.closing, l.header.Session)
		s.mu.Unlock()
		s.signal()
	}
	return err
}

// Selected sends A's selection certificate to its origin.
func (s *SessionCarrier) Selected(ctx context.Context, to record.Launch, frame []byte) error {
	return s.dataTo(ctx, to, frame)
}

// Data sends one creator frame (an origin's fragment, choice or result, or
// M's acceptance).
func (s *SessionCarrier) Data(ctx context.Context, to record.Launch, frame []byte) error {
	return s.dataTo(ctx, to, frame)
}

// Published sends A's PUBLISHED to an origin.
func (s *SessionCarrier) Published(ctx context.Context, to record.Launch, p record.Published) error {
	return s.controlTo(ctx, to, p)
}

// Control sends an origin's control body. Its header must be the current
// session's header towards to; a body built for an older session is refused.
func (s *SessionCarrier) Control(ctx context.Context, to record.Launch, c record.NormalControl) error {
	l, err := s.link(to)
	if err != nil {
		return err
	}
	if c.Header != l.header {
		return fmt.Errorf("%w: control header is not the current session's", ErrNotReady)
	}
	raw, err := record.EncodeControl(c)
	if err != nil {
		return err
	}
	return s.send(ctx, l, transport.NormalControl, controlClass(c.Payload), raw)
}

// controlTo wraps payload in the current session's header towards to.
func (s *SessionCarrier) controlTo(ctx context.Context, to record.Launch, payload any) error {
	l, err := s.link(to)
	if err != nil {
		return err
	}
	raw, err := record.EncodeControl(record.NormalControl{Header: l.header, Payload: payload})
	if err != nil {
		return err
	}
	return s.send(ctx, l, transport.NormalControl, controlClass(payload), raw)
}

func (s *SessionCarrier) dataTo(ctx context.Context, to record.Launch, frame []byte) error {
	l, err := s.link(to)
	if err != nil {
		return err
	}
	return s.send(ctx, l, transport.Data, transport.Live, slices.Clone(frame))
}

// sendControl sends an encoded control frame (a manifest or READY).
func (s *SessionCarrier) sendControl(ctx context.Context, to record.Launch, raw []byte, class transport.Class) error {
	l, err := s.link(to)
	if err != nil {
		return err
	}
	return s.send(ctx, l, transport.NormalControl, class, raw)
}

// link returns the registered session towards the exact launch to.
func (s *SessionCarrier) link(to record.Launch) (carrierLink, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch l, ok := s.links[to.Node]; {
	case s.closed:
		return carrierLink{}, ErrCarrierClosed
	case to == s.repl.local:
		return carrierLink{}, fmt.Errorf("%w: a local delivery is not carried", ErrNotReady)
	case !ok || l.launch != to:
		return carrierLink{}, fmt.Errorf("%w: no session with %v", ErrNotReady, to.Node)
	default:
		return *l, nil
	}
}

// readyLinks returns the registered sessions that are READY here.
func (s *SessionCarrier) readyLinks() []carrierLink {
	s.mu.Lock()
	links := make([]carrierLink, 0, len(s.links))
	for _, l := range s.links {
		links = append(links, *l)
	}
	s.mu.Unlock()
	return slices.DeleteFunc(links, func(l carrierLink) bool { return !s.repl.SessionReady(l.header.Session) })
}

// send frames body on l, checks it with the Authorizer as the socket
// Endpoint would (Outgoing) and writes the exact 3.0 envelope.
func (s *SessionCarrier) send(ctx context.Context, l carrierLink, kind transport.Kind, class transport.Class, body []byte) error {
	conn, err := l.link.Connection(class)
	if err != nil {
		return err
	}
	correlation, err := newCorrelation()
	if err != nil {
		return err
	}
	local := s.repl.local
	f := transport.Frame{Kind: kind, Class: class, Session: l.header.Session, Connection: conn, Source: local.Node, SourceIncarnation: local.Incarnation,
		Destination: l.launch.Node, DestinationIncarnation: l.launch.Incarnation, Correlation: correlation, Binding: l.header.Closure, Body: body}
	if err := s.repl.auth.Check(l.peer, f, transport.Outgoing); err != nil {
		return fmt.Errorf("normalnode: outbound refused: %w", err)
	}
	wire, err := transport.EncodeNormalFrame(f, transport.MaxMessage, runtimeCapability)
	if err != nil {
		return err
	}
	return l.link.Send(ctx, class, wire)
}

// controlClass is the transport class fixed by control kind (Transport.md,
// R01 addendum): session facts and DURABLE/PUBLISHED on Control, the rest Live.
func controlClass(payload any) transport.Class {
	switch payload.(type) {
	case record.SessionManifest, record.SessionReady, record.Durable, record.Published, record.FormationVote:
		return transport.Control
	}
	return transport.Live
}
