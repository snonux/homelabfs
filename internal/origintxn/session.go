package origintxn

import (
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

var (
	// ErrUnresolved: a request the retirement covers is not terminal, or a
	// close would leave a request above the floor.
	ErrUnresolved = errors.New("origintxn: a request the retirement covers is not terminal")
	// ErrSessionState: the session is unknown, CLOSED or already changing, or
	// its floor is not below the wanted one.
	ErrSessionState = errors.New("origintxn: the session does not admit this step")
	// ErrFloorStep: one floor record retires at most FloorStep numbers.
	ErrFloorStep = errors.New("origintxn: a floor record retires at most 1024 numbers")
)

// FloorStep is the range limit of one TxnFloor.
const FloorStep = 1024

// SessionStatus is what A can prove about a session. Floor and Closed hold
// from the first moment of a successor, because an earlier authority proved
// them; Settled is false while this chain still protects a record of the
// session, and Closing true while that is its tombstone. Target is above Floor while a floor is
// under way. Opening is true while the OPEN record is: a run that was refused ends that too.
type SessionStatus struct {
	Open, Closing, Closed, Settled, Opening bool
	Floor, Target                           uint64
}

// retirement is the session chain behind its OPEN record.
type retirement struct {
	latest        *protected // the last floor or CLOSED record of this chain
	issued        uint64     // the floor latest states
	floor, target uint64
	closing       bool
	closed        bool
	pending       int
}

func (s *Sequencer) retirement(id fsapi.SessionID) *retirement {
	r := s.retired[id]
	if r == nil {
		r = &retirement{}
		s.retired[id] = r
	}
	return r
}

// Session reports a session. It is all false for an unknown one.
func (s *Sequencer) Session(id fsapi.SessionID) SessionStatus {
	_, open := s.sessions[id]
	r := s.retired[id]
	if r == nil {
		return SessionStatus{Open: open, Settled: open, Opening: s.opening[id]}
	}
	return SessionStatus{Opening: s.opening[id], Open: open && !r.closing, Closing: open && r.closing && !r.closed, Closed: r.closed, Settled: open && r.pending == 0, Floor: r.floor, Target: r.target}
}

// unusable reports a request number that may never be claimed again, or not
// while a floor or close is under way.
func (s *Sequencer) unusable(id record.RequestID) (retired, pending bool) {
	r := s.retired[id.Session]
	if r == nil {
		return false, false
	}
	retired = r.closed || id.Number <= r.floor
	return retired, !retired && (r.closing || id.Number <= r.target)
}

// RetireSession protects a floor at through: every number up to it is unusable
// from then on, and A forgets the requests it covers. All of them must be
// terminal now. None can be added later, since Execute refuses numbers up to a
// floor that is under way.
func (s *Sequencer) RetireSession(o record.Launch, operation record.UUID, id fsapi.SessionID, through uint64) error {
	status := s.Session(id)
	switch {
	case !status.Open || !status.Settled || through <= status.Floor:
		return ErrSessionState
	case through-status.Floor > FloorStep:
		return ErrFloorStep
	}
	for rid, t := range s.txns {
		if rid.Session == id && rid.Number <= through && t.result == nil {
			return ErrUnresolved
		}
	}
	return s.queueFloor(o, operation, id, through)
}

func (s *Sequencer) queueFloor(o record.Launch, operation record.UUID, id fsapi.SessionID, through uint64) error {
	r := s.retirement(id)
	target := r.target
	r.target = max(r.target, through)
	r.pending++
	build := func(h record.TxnSlot) (any, error) {
		return record.TxnFloor{Header: h, Session: s.sessions[id], Previous: s.sessionTail(id), PreviousFloor: r.issued, NewFloor: through, Terminal: s.terminals(id, r.issued, through)}, nil
	}
	terminals := int(min(through-min(through, r.issued), FloorStep))
	return s.submit(&single{ordinary: Ordinary{Origin: o, Volume: id.Anchor, Operation: operation, Build: build}, reissue: true, content: terminals * refBytes, after: func(p protected) {
		r.latest, r.issued, r.floor = &p, through, max(r.floor, through)
		r.pending--
		for rid := range s.txns {
			if rid.Session == id && rid.Number <= through {
				delete(s.txns, rid)
			}
		}
	}, undo: func() { r.target, r.pending = target, r.pending-1 }})
}

// CloseSession protects the session's permanent tombstone. The floor must
// cover every request of the session, a floor under way included.
func (s *Sequencer) CloseSession(o record.Launch, operation record.UUID, id fsapi.SessionID) error {
	status := s.Session(id)
	if !status.Open || status.Closed {
		return ErrSessionState
	}
	if err := s.orderedClose(id); err != nil {
		return err
	}
	for rid := range s.txns {
		if rid.Session == id && rid.Number > max(status.Floor, status.Target) {
			return ErrUnresolved
		}
	}
	return s.queueClose(o, operation, id)
}

func (s *Sequencer) queueClose(o record.Launch, operation record.UUID, id fsapi.SessionID) error {
	r := s.retirement(id)
	r.closing = true
	r.pending++
	build := func(h record.TxnSlot) (any, error) {
		open, err := decodeGrant(s.frames[s.sessions[id]])
		if err != nil {
			return nil, err
		}
		p, ok := open.rec.Payload.(record.TxnSession)
		if !ok {
			return nil, fmt.Errorf("origintxn: close without the session's OPEN record")
		}
		tail := s.sessionTail(id)
		p.Header, p.State, p.Floor, p.Previous = h, record.TxnSessionClosed, r.issued, &tail
		return p, nil
	}
	return s.submit(&single{ordinary: Ordinary{Origin: o, Volume: id.Anchor, Operation: operation, Build: build}, reissue: true, after: func(p protected) {
		r.latest, r.closed = &p, true
		r.pending--
	}, undo: func() { r.closing, r.pending = false, r.pending-1 }})
}

func (s *Sequencer) sessionTail(id fsapi.SessionID) record.NormalRef {
	if r := s.retired[id]; r != nil && r.latest != nil {
		return r.latest.ref
	}
	return s.sessions[id]
}

// terminals lists this chain's results in (from, through]. The results of an
// earlier authority are bound by the chain's Baseline instead.
func (s *Sequencer) terminals(id fsapi.SessionID, from, through uint64) []record.NormalRef {
	var out []record.NormalRef
	for rid, t := range s.txns {
		if rid.Session != id || rid.Number <= from || rid.Number > through || t.result == nil {
			continue
		}
		if _, here := s.frames[t.result.ref]; here {
			out = append(out, t.result.ref)
		}
	}
	slices.SortFunc(out, compareRefs)
	return out
}
