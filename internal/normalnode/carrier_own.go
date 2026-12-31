package normalnode

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// The carrier's part of A's own writes (r15 slice 4d-4g, part 2;
// docs/spec/Transactions/08-one-order-own-writes.md, item 6). A's own origin and A's Machine
// are in one process. What one says to the other is not carried: it is put into a queue,
// and the carrier's worker hands it over. It is never handed over inside the call that
// sends it, for the sender may hold the stream lock or the origin's lock, which the step
// that takes the message needs. Only a carrier with an end of the one order does this, so
// only one whose node has runs.

// ownMessage is one message of this node to itself: a control body or a creator frame.
type ownMessage struct {
	control *record.NormalControl
	data    []byte
	header  record.ControlHeader // of a data frame: A to itself when it was handed over
}

// session is the session in which m was made.
func (m ownMessage) session() record.UUID {
	if m.control != nil {
		return m.control.Header.Session
	}
	return m.header.Session
}

// toSelf reports whether a message for to is one of this node to itself that is handed
// over. Without the one order it is refused as before: a local delivery is not carried.
func (s *SessionCarrier) toSelf(to record.Launch) bool {
	return s.order != nil && to == s.repl.local
}

// handOver queues m for the worker. The queue has the limit of the inbox: a node that
// asks itself faster than it answers is told BUSY, as a full inbox ends a session.
func (s *SessionCarrier) handOver(m ownMessage) error {
	s.mu.Lock()
	switch {
	case s.closed:
		s.mu.Unlock()
		return ErrCarrierClosed
	case len(s.own) >= maxInbox:
		s.mu.Unlock()
		return fmt.Errorf("normalnode: the queue of this node's messages to itself is full: %w", fsapi.Busy)
	}
	s.own = append(s.own, m)
	s.mu.Unlock()
	s.signal()
	return nil
}

// handOverControl queues a control body of A's Machine for A's origin.
func (s *SessionCarrier) handOverControl(payload any) error {
	header, err := s.repl.ownHeader()
	if err != nil {
		return err
	}
	return s.handOver(ownMessage{control: &record.NormalControl{Header: header, Payload: payload}})
}

// handOwn hands the oldest message of this node to itself over; false: there is none. A
// step that fails ends the session that A's origin is bound to, as a carried message ends
// its own: the origin goes on with the next one.
func (s *SessionCarrier) handOwn(ctx context.Context) bool {
	s.mu.Lock()
	if len(s.own) == 0 || s.closed {
		s.mu.Unlock()
		return false
	}
	m := s.own[0]
	s.own = s.own[1:]
	s.busy = true
	s.mu.Unlock()
	// A message of a session that ended is dropped: it ends no session, for its own has
	// ended and the one of now did nothing (H1 of the review of 4d-4g part 2).
	// Nor does a stopped A end the session: it takes nothing and answers nothing (G1).
	if err := s.receiveOwn(ctx, m); err != nil && !errors.Is(err, errOwnStale) && !stoppedA(err) {
		s.fail(m.session(), err)
	}
	return true
}

func (s *SessionCarrier) receiveOwn(ctx context.Context, m ownMessage) error {
	if m.control == nil {
		return s.repl.ownData(ctx, m.header, m.data)
	}
	c := *m.control
	switch c.Payload.(type) {
	case record.Request:
		if s.planner == nil {
			return fmt.Errorf("normalnode: no REQUEST planner (G-09): %w", fsapi.Unsupported)
		}
		p, err := s.planner(ctx, c)
		if err != nil {
			return err
		}
		return s.repl.ownRequest(ctx, c, p)
	case record.RequestReply:
		err := s.repl.ownRefused(c)
		if s.observe != nil {
			s.observe(c)
		}
		return err
	}
	return s.repl.ownControl(ctx, c)
}
