package normalnode

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

// Inbound half of the SessionCarrier.

// Deliver accepts one exact normal 3.0 envelope that arrived on class of a
// registered session. It decodes the envelope, matches its transport
// identity to the session and queues it; it never calls Replication, so a
// link may call it from any goroutine, even one inside a Replication, role,
// stream or origin lock. The Authorizer check and the dispatch run on the
// carrier's worker. An envelope that arrives before Open registered its
// session is refused, so a link holds what it reads until Open returned (as
// a socket reader started after Open does).
func (s *SessionCarrier) Deliver(class transport.Class, wire []byte) error {
	f, err := transport.DecodeNormalFrame(wire, transport.MaxMessage, s.capability())
	if err != nil {
		return err
	}
	if f.Class != class {
		return fmt.Errorf("normalnode: envelope class differs from its connection")
	}
	l, err := s.sessionOf(f)
	if err != nil {
		return err
	}
	if conn, err := l.link.Connection(class); err != nil || conn != f.Connection {
		return fmt.Errorf("normalnode: envelope connection is not the session's")
	}
	return s.enqueue(inbound{session: l.header.Session, on: l, frame: f})
}

// sessionOf returns the registered session f was sent on, to this launch.
func (s *SessionCarrier) sessionOf(f transport.Frame) (*carrierLink, error) {
	local := s.repl.local
	s.mu.Lock()
	defer s.mu.Unlock()
	l, ok := s.links[f.Source]
	switch {
	case s.closed:
		return nil, ErrCarrierClosed
	case !ok || f.SourceIncarnation != l.launch.Incarnation || f.Session != l.header.Session:
		return nil, fmt.Errorf("%w: envelope for no registered session", ErrNotReady)
	case f.Destination != local.Node || f.DestinationIncarnation != local.Incarnation:
		return nil, fmt.Errorf("normalnode: envelope for another launch")
	}
	return l, nil
}

// enqueue queues one message. A full inbox drops it and closes its session
// on the worker: a lost message breaks the session's protocol state.
func (s *SessionCarrier) enqueue(m inbound) error {
	s.mu.Lock()
	full := len(s.inbox) >= maxInbox
	if full {
		s.closing = append(s.closing, m.session)
	} else {
		s.inbox = append(s.inbox, m)
	}
	s.mu.Unlock()
	s.signal()
	if full {
		return fmt.Errorf("normalnode: carrier inbox full: %w", fsapi.Busy)
	}
	return nil
}

// run is the worker: it dispatches the inbox in arrival order, outside every
// lock, until Close.
func (s *SessionCarrier) run() {
	defer close(s.done)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for range s.wake {
		for {
			m, closing, ok := s.next()
			if !ok {
				return
			}
			for _, id := range closing {
				s.repl.CloseSession(id)
			}
			s.sayOrder(ctx)
			if m != nil {
				if err := s.receive(ctx, *m); err != nil {
					s.fail(m.session, err)
				}
			}
			handed := s.handOwn(ctx)
			s.idle()
			if m == nil && !handed {
				break
			}
		}
	}
}

// next takes the pending session closes and the oldest message; ok is false
// once the carrier is closed.
func (s *SessionCarrier) next() (*inbound, []fsapi.UUID, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, nil, false
	}
	closing := s.closing
	s.closing = nil
	s.busy = len(closing) > 0 || len(s.inbox) > 0
	if len(s.inbox) == 0 {
		return nil, closing, true
	}
	m := s.inbox[0]
	s.inbox = s.inbox[1:]
	return &m, closing, true
}

// fail records a refusal and closes the session it arrived on.
func (s *SessionCarrier) fail(id fsapi.UUID, err error) {
	s.mu.Lock()
	s.lastErr = err
	s.mu.Unlock()
	s.repl.CloseSession(id)
}

// dispatch checks one message with the Authorizer (Incoming) and hands it to
// Replication. A message whose session was dropped meanwhile is discarded.
func (s *SessionCarrier) dispatch(ctx context.Context, m inbound) error {
	l := m.on
	// Publish before either the registration or the authorizer check.
	// If exclusion missed this store, CloseSession already dropped the
	// binding and this dispatch cannot pass both checks.
	if s.repl.ordered {
		s.dispatching.Store(l)
		defer s.dispatching.Store(nil)
	}
	if !s.current(l) {
		return nil
	}
	if err := s.repl.auth.Check(l.peer, m.frame, transport.Incoming); err != nil {
		return fmt.Errorf("normalnode: inbound refused: %w", err)
	}
	if m.frame.Kind == transport.Frontend {
		return s.lab.receive(l, m.frame)
	}
	if m.frame.Kind == transport.NormalControl {
		return s.control(ctx, *l, m.frame.Body)
	}
	if take := s.progress.Load(); m.frame.Kind == transport.Progress && take != nil {
		return (*take)(l.launch, l.header.Session, m.frame.Body)
	}
	return s.data(ctx, *l, m.frame.Body)
}

// data routes one DATA frame that the Authorizer let in: one about a phase grant to this
// node's End of the one order, any other to the Replication.
func (s *SessionCarrier) data(ctx context.Context, l carrierLink, frame []byte) error {
	if mine, err := s.phaseFrame(ctx, l, frame); mine {
		return err
	}
	return s.repl.Data(ctx, reversed(l.header), frame)
}

// idle marks the worker done with what next handed it.
func (s *SessionCarrier) idle() {
	s.mu.Lock()
	s.busy = false
	s.mu.Unlock()
}

// current reports whether l is still registered.
func (s *SessionCarrier) current(l *carrierLink) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.links[l.peer.Node] == l
}

// control routes one control body: the session facts drive READY, REQUEST
// needs the Planner (G-09), READ_REQUEST is served and answered, replies go
// to Observe, a FORMATION_VOTE is kept on its session (W1, z45), a
// PLACEMENT_SUMMARY or PLACEMENT_ACK goes to the placement exchange (W6; a
// lifetime without one drops a summary) and every other body goes to
// Replication.Control.
func (s *SessionCarrier) control(ctx context.Context, l carrierLink, raw []byte) error {
	c, err := record.DecodeControl(raw)
	if err != nil {
		return err
	}
	id := l.header.Session
	switch c.Payload.(type) {
	case record.Request:
		s.lab.heard(l, true)
	case record.ReadRequest:
		s.lab.heard(l, false)
	}
	switch c.Payload.(type) {
	case record.SessionManifest:
		s.noteJournal(l, c.Payload.(record.SessionManifest))
		if err := s.peerManifest(ctx, l, raw); err != nil {
			return err
		}
		if err := s.repl.resumeOrigin(ctx, id); err != nil {
			return err
		}
		return s.orderReady(ctx, l)
	case record.SessionReady:
		if err := s.repl.PeerReady(id, raw); err != nil {
			return err
		}
		if err := s.repl.resumeOrigin(ctx, id); err != nil {
			return err
		}
		return s.orderReady(ctx, l)
	case record.Request:
		return s.request(ctx, c)
	case record.ReadRequest:
		return s.read(ctx, l, c)
	case record.RequestReply, record.ReadReply:
		s.repl.requestRefused(c)
		if s.observe != nil {
			s.observe(c)
		}
		return nil
	case record.FormationVote:
		return s.repl.formationVote(id, c)
	case record.EarlierDataChecked:
		return s.repl.peerChecked(id, c.Payload.(record.EarlierDataChecked).Rule)
	case record.SnapshotAsk, record.SnapshotAnswer:
		return s.repl.snapshotControl(ctx, s, l, c)
	case record.OrderKnown, record.OrderCertificates:
		return s.orderControl(ctx, l, c.Payload)
	case record.OrderStart, record.OrderStartProven:
		if take := s.starts.Load(); take != nil {
			(*take)(l.launch.Node, c.Header.Authority, c.Payload)
		}
		return nil
	case record.PlacementSummary, record.PlacementAck:
		if s.placement != nil {
			s.placement(c, raw)
		}
		return nil
	}
	if record.TransactionControl(c.Payload) {
		return s.transaction(ctx, l, c)
	}
	return s.repl.Control(ctx, c)
}

// noteJournal keeps which frame l's peer names as the first of its journal. A manifest that
// is refused ends the session, and then only the fill would ask, which holds a frame against it.
func (s *SessionCarrier) noteJournal(l carrierLink, m record.SessionManifest) {
	ref := firstFrame(m, l.launch)
	if ref == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if now := s.links[l.launch.Node]; now != nil && now.header.Session == l.header.Session {
		now.journal = ref
	}
	if s.begun == nil {
		s.begun = map[fsapi.UUID]record.NormalRef{}
	}
	s.begun[l.launch.Node] = *ref
}

// begins is the first frame of node's own journal, by the last manifest that named one.
func (s *SessionCarrier) begins(node fsapi.UUID) (record.NormalRef, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ref, ok := s.begun[node]
	return ref, ok
}

// peerManifest records the peer's manifest and sends READY unless the local
// manifest still names a missing dependency. A node that looked for earlier data
// tells A so right after its READY, on the same connection.
func (s *SessionCarrier) peerManifest(ctx context.Context, l carrierLink, raw []byte) error {
	id := l.header.Session
	if err := s.repl.PeerManifest(id, raw); err != nil {
		return err
	}
	ready, err := s.repl.LocalReady(id)
	if errors.Is(err, ErrDependencyMissing) {
		return nil // reconnect once the dependency arrived
	}
	if err != nil {
		return err
	}
	if err := s.sendControl(ctx, l.launch, ready, transport.Control); err != nil {
		return err
	}
	if !s.repl.tellsChecked(l.launch) {
		return nil
	}
	return s.controlTo(ctx, l.launch, record.EarlierDataChecked{Rule: s.repl.earlierRule()})
}

// read serves one READ_REQUEST and sends its reply. A read the server
// refuses (no published cut, an unknown object) stays unanswered and is
// recorded, but keeps the session: a read carries no protocol state.
func (s *SessionCarrier) read(ctx context.Context, l carrierLink, c record.NormalControl) error {
	reply, err := s.repl.Reads().Serve(ctx, c)
	if err != nil {
		s.mu.Lock()
		s.lastErr = fmt.Errorf("normalnode: read refused: %w", err)
		s.mu.Unlock()
		return nil
	}
	return s.controlTo(ctx, l.launch, reply.Payload)
}

func (s *SessionCarrier) request(ctx context.Context, c record.NormalControl) error {
	if from := c.Header.Sender; s.repl.gaveUp(from.Node) && !s.repl.claimed(from) {
		return fmt.Errorf("normalnode: a request of node %v, which a takeover gave up: %w", from.Node, ErrKeepsCopies)
	}
	if s.planner == nil {
		return fmt.Errorf("normalnode: no REQUEST planner (G-09): %w", fsapi.Unsupported)
	}
	p, err := s.planner(ctx, c)
	if err != nil {
		return err
	}
	_, err = s.repl.Request(ctx, c, p)
	return err
}
