package fsservice

// TransactionGate is the closure's admission gate: the snapshot barrier (task
// 9b5) and every install close it. While it is closed the service claims no new
// identity and opens no new session; it answers AuthorityUnavailable and the
// identity stays unused. What was admitted before goes on to its outcome, a
// resumption included, so that the closure can drain.
//
// Closed is called under the service's lock, before anything is claimed. So
// once the gate is closed, a Quiescent that returns true is final: whatever
// passed the gate before is then finished.
type TransactionGate interface{ Closed() bool }

// Quiescent reports that no session, transaction or resumption is under way and
// no frame of this service can still be written behind a closed gate. A failed
// or closed service never is: what it left open is unknown.
func (s *TransactionService) Quiescent() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.down() || len(s.open) > 0 || !s.protected() {
		return false
	}
	select {
	case <-s.resumed:
		return true
	default:
		return false
	}
}
