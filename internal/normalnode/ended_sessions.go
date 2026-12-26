package normalnode

import (
	"sync"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// endedSessions holds the sessions that ended and whose queued requests are not
// withdrawn yet. Its lock is a leaf: a session that ends is noted at once, also
// while a step of A holds the stream lock, and that step sees it before it
// dispatches the next request.
type endedSessions struct {
	mu  sync.Mutex
	ids []fsapi.UUID
}

func (e *endedSessions) note(id fsapi.UUID) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ids = append(e.ids, id)
}

func (e *endedSessions) take() []fsapi.UUID {
	e.mu.Lock()
	defer e.mu.Unlock()
	ids := e.ids
	e.ids = nil
	return ids
}

// noteEndedLocked notes a session at the moment it is removed, so before its
// link closes, and for an install before the hook of any other session runs.
func (r *Replication) noteEndedLocked(id fsapi.UUID) {
	if r.roles == nil {
		return
	}
	r.roles.mu.Lock()
	c := r.roles.closure
	r.roles.mu.Unlock()
	if c != nil && c.clients {
		c.ended.note(id)
	}
}

// withdrawEnded takes back the queued requests of every noted session; it runs
// inside serial.Sequence. A Machine error is a lease that was released before:
// the request is gone either way, and the step may be another node's.
func (c *closure) withdrawEnded() {
	for _, id := range c.ended.take() {
		_ = c.machine.Withdraw(id)
		if s := c.syncRoute; s != nil && s.header.Session == id && c.machine.CancelBarrier(s.request.Origin, s.request.Operation) {
			s.clear()
		}
	}
}

// withdraw takes back what a closed session left in the Machine's queue. Without
// the client path nothing waits there, and it does not take the stream lock.
//
// It does not dispatch: a request behind a withdrawn one that waited for room in
// the journal goes on with A's next message.
func (c *closure) withdraw(id fsapi.UUID) {
	if !c.clients {
		return
	}
	c.ended.note(id)                                                   // a step may have taken the first note before the request came
	_ = c.serial.quiet(func() error { c.withdrawEnded(); return nil }) // also on a stopped A
}
