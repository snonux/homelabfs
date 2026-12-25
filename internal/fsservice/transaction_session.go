package fsservice

import (
	"errors"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/origintxn"
)

// retirementWaiter waits for a floor at through and, with end, for the
// session's tombstone.
type retirementWaiter struct {
	session    fsapi.SessionID
	through    uint64
	end        bool
	completion *fsapi.Completion[fsapi.SessionOutcome]
}

// RetireSession protects a retirement floor, and with Close the session's
// tombstone behind it. The answer states only a floor that is protected.
//
// PENDING means that nothing was changed for this call: a request the floor
// would cover is still open, a close would leave a request above the floor, or
// another retirement of the session is under way. The caller repeats it. One
// call advances the floor by at most origintxn.FloorStep numbers.
func (s *TransactionService) RetireSession(r fsapi.RetirementRequest) *fsapi.Completion[fsapi.SessionOutcome] {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := r.Session()
	w := retirementWaiter{session: id, through: r.Through(), end: r.Close(), completion: fsapi.NewCompletion[fsapi.SessionOutcome]()}
	if out, ok := s.retired(w); ok {
		return completed(out)
	}
	status := s.seq.Session(id)
	changing := status.Target > status.Floor || !status.Open || !status.Settled
	if changing {
		// The same retirement again drives a stalled exchange.
		if w.through > status.Target || w.end && status.Open {
			return completed(sessionPending(id, status))
		}
		s.resend()
	} else if out, ok := s.startRetirement(w, status); !ok {
		return completed(out)
	}
	s.retirements = append(s.retirements, w)
	s.pump()
	return w.completion
}

func sessionPending(id fsapi.SessionID, status origintxn.SessionStatus) fsapi.SessionOutcome {
	return fsapi.SessionOutcome{Session: id, State: fsapi.SessionPending, RetiredThrough: status.Floor}
}

// retired answers what needs no new record.
func (s *TransactionService) retired(w retirementWaiter) (fsapi.SessionOutcome, bool) {
	status := s.seq.Session(w.session)
	out := fsapi.SessionOutcome{Session: w.session, RetiredThrough: status.Floor}
	_, known := s.sessions[w.session]
	switch {
	case s.down():
		out.State, out.Uncertainty, out.RetiredThrough = fsapi.SessionIndeterminate, fsapi.MissingAuthority, 0
	case status.Closed:
		out.State = fsapi.SessionClosed
	case !status.Open && (!known || !s.opened(w.session)):
		out.State, out.Uncertainty = fsapi.SessionIndeterminate, fsapi.MissingHistory
	case status.Open && !w.end && w.through <= status.Floor:
		out.State = fsapi.SessionReady
	default:
		return out, false
	}
	return out, true
}

// opened reports a session whose OPEN record this chain protected, closing or
// not.
func (s *TransactionService) opened(id fsapi.SessionID) bool {
	status := s.seq.Session(id)
	return status.Open || status.Closing
}

// startRetirement queues the records of a new retirement. It claims nothing
// unless all of it can go ahead.
func (s *TransactionService) startRetirement(w retirementWaiter, status origintxn.SessionStatus) (fsapi.SessionOutcome, bool) {
	refuse := func(code fsapi.TransactionCode) (fsapi.SessionOutcome, bool) {
		return fsapi.SessionOutcome{Session: w.session, State: fsapi.SessionRejected, RetiredThrough: status.Floor, Code: code}, false
	}
	floor := max(status.Floor, w.through)
	switch {
	case s.config.Gate.Closed():
		return refuse(fsapi.AuthorityUnavailable)
	case floor-status.Floor > origintxn.FloorStep:
		return refuse(fsapi.ResourceLimit)
	}
	for id, r := range s.requests {
		if id.Session == w.session && (id.Number <= floor && r.terminal == nil || w.end && id.Number > floor) {
			return sessionPending(w.session, status), false
		}
	}
	if err := s.seq.Together(func() error { // two runs could change places
		if floor > status.Floor {
			operation, err := s.operation()
			if err != nil {
				return err
			}
			if err := s.seq.RetireSession(s.self, operation, w.session, floor); err != nil {
				return err
			}
		}
		if !w.end {
			return nil
		}
		operation, err := s.operation()
		if err != nil {
			return err
		}
		return s.seq.CloseSession(s.self, operation, w.session)
	}); err != nil {
		return refuse(retirementCode(err))
	}
	return fsapi.SessionOutcome{}, true
}

func retirementCode(err error) fsapi.TransactionCode {
	if errors.Is(err, origintxn.ErrFloorStep) {
		return fsapi.ResourceLimit
	}
	return fsapi.AuthorityUnavailable
}

// settleRetirements answers what became protected and forgets the requests the
// floors cover.
func (s *TransactionService) settleRetirements() {
	waiting := s.retirements[:0]
	for _, w := range s.retirements {
		if out, ok := s.retired(w); ok {
			finish(out, []*fsapi.Completion[fsapi.SessionOutcome]{w.completion})
		} else if status := s.seq.Session(w.session); status.Open && status.Settled { // the Order refused the run
			finish(fsapi.SessionOutcome{Session: w.session, State: fsapi.SessionRejected, RetiredThrough: status.Floor, Code: fsapi.AuthorityUnavailable}, []*fsapi.Completion[fsapi.SessionOutcome]{w.completion})
		} else {
			waiting = append(waiting, w)
		}
	}
	s.retirements = waiting
	for id, r := range s.requests {
		if r.terminal != nil && len(r.conflicts) == 0 && s.unusable(id) {
			delete(s.requests, id)
		}
	}
}

// unusable reports a number at or below a protected floor, or any number of a
// CLOSED session.
func (s *TransactionService) unusable(id fsapi.TransactionID) bool {
	status := s.seq.Session(id.Session)
	return status.Closed || id.Number <= status.Floor
}
