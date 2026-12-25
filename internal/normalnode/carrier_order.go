package normalnode

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/orderwire"
	"git.buetow.org/homelabfs/internal/transport"
)

// The carrier's part of the one order (r15 slice 4d-2). Without CarrierConfig.Order
// nothing here runs, and OrderKnown or OrderCertificates ends its session.

// orderSender sends to one peer on one session, all of it on the live connection. A message
// that is lost ends the session, for A sends it again only at the next READY.
type orderSender struct {
	s *SessionCarrier
	l carrierLink
}

func (o orderSender) Control(ctx context.Context, payload any) error {
	raw, err := record.EncodeControl(record.NormalControl{Header: o.l.header, Payload: payload})
	if err != nil {
		return err
	}
	return o.send(ctx, transport.NormalControl, controlClass(payload), raw)
}

func (o orderSender) Data(ctx context.Context, frame []byte) error {
	return o.send(ctx, transport.Data, transport.Live, frame)
}

// send leaves a session that was not READY yet alone: its own READY is still to come, and
// ending it would end the one that brings the message. It asks the Authorizer, whose lock
// is a leaf: an install has that of the Replication while it waits for A's stream lock.
func (o orderSender) send(ctx context.Context, kind transport.Kind, class transport.Class, body []byte) error {
	if !o.s.repl.auth.Ready(o.l.header.Session) {
		return o.s.send(ctx, o.l, kind, class, body)
	}
	return o.s.sendOrEnd(ctx, o.l, kind, class, body)
}

func (s *SessionCarrier) orderEnd() *orderwire.End {
	if s.order == nil {
		return nil
	}
	return s.order()
}

func (s *SessionCarrier) orderControl(ctx context.Context, l carrierLink, payload any) error {
	e := s.orderEnd()
	if e == nil {
		return fmt.Errorf("normalnode: %T without the one order here: %w", payload, fsapi.Unsupported)
	}
	return e.Control(ctx, l.launch, payload, orderSender{s, l})
}

// orderReady gives B's word on a session that just became READY.
func (s *SessionCarrier) orderReady(ctx context.Context, l carrierLink) error {
	e := s.orderEnd()
	if e == nil || !s.repl.SessionReady(l.header.Session) {
		return nil
	}
	return e.Ready(ctx, l.launch, orderSender{s, l})
}

// phaseFrame takes a DATA about a phase grant; false: it is another one.
//
// The Authorizer let the frame in, but an install may have ended its session since, under
// the lock of the Replication. So the session is asked again there, as Replication.Data
// asks for every other frame: a frame of an ended session is refused, not READY, and the
// sender has it again on the next one. Without that the frame meets one of two wrong ends.
// During the install there is no End, and the frame looked like one that no node routes.
// After it there is a new End with an empty book, which judged a frame that the
// certificates of the old session went before, or answered it on a session that is gone.
//
// A node with runs that has no End on a READY session has no role in the order: then the
// frame is another one, which the Replication refuses as not routed.
func (s *SessionCarrier) phaseFrame(ctx context.Context, l carrierLink, frame []byte) (bool, error) {
	if s.order == nil || !orderwire.Phase(frame) {
		return false, nil
	}
	// The End first, then the session: if the session is READY afterwards, no install ended it
	// before, so the End is the one of its install.
	e := s.order()
	if err := s.repl.Admit(reversed(l.header)); err != nil { // it waits for an install, which has the lock
		return true, err
	}
	if e == nil {
		return false, nil
	}
	return true, e.Frame(ctx, l.launch, frame, orderSender{s, l})
}

// SendPhase sends a message of this node's phase engine to m.To (orderwire.End.Send). If
// there is no session, that is an error, but what A sends goes over the next one.
func (s *SessionCarrier) SendPhase(ctx context.Context, m origintxn.Message) error {
	e := s.orderEnd()
	if e == nil {
		return fmt.Errorf("%w: no one order here", ErrNotReady)
	}
	l, err := s.link(m.To)
	if err != nil {
		return errors.Join(err, e.Send(ctx, m, nil))
	}
	return e.Send(ctx, m, orderSender{s, l})
}

// CertificatesAhead gives the partner b what is due of the certificates that it lacks.
func (s *SessionCarrier) CertificatesAhead(ctx context.Context, b record.Launch) error {
	l, err := s.link(b)
	if err != nil {
		return err
	}
	e := s.orderEnd()
	if e == nil {
		return fmt.Errorf("%w: no one order here", ErrNotReady)
	}
	return e.Ahead(ctx, orderSender{s, l})
}

// TellOrder lets the worker say B's word as soon as it can. It only takes a leaf lock, so
// it may be called where the word is taken back (origintxn.Partners.New). Without a READY
// session with A the next one says it.
func (s *SessionCarrier) TellOrder() {
	s.mu.Lock()
	s.orderDue = true
	s.mu.Unlock()
	s.signal()
}

// sayOrder is the worker's part of TellOrder.
func (s *SessionCarrier) sayOrder(ctx context.Context) {
	s.mu.Lock()
	due := s.orderDue
	s.orderDue, s.busy = false, s.busy || due
	s.mu.Unlock()
	e := s.orderEnd()
	if !due || e == nil {
		return
	}
	for _, l := range s.readyLinks() {
		if !e.IsSequencer(l.launch) {
			continue
		}
		if err := e.Say(ctx, orderSender{s, l}); err != nil {
			s.fail(l.header.Session, err)
		}
	}
}
