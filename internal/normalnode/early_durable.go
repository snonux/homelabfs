package normalnode

import (
	"fmt"
	"sync"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// maxEarlyDurable bounds the DURABLE assertions of one session that wait for
// their frame. An origin has at most this many operations at A (memoryLimits).
const maxEarlyDurable = 64

// earlyDurable holds the DURABLE assertions that overtook the frame they name:
// they travel on the control socket, the frame on the live one (Transport.md,
// "Ordering"). One that waits binds nothing: A handles it as if it arrived with
// its frame, on the same session. What waits ends with its session (drop), or
// with the next one of that node.
type earlyDurable struct {
	mu   sync.Mutex
	node map[record.UUID]*earlySession
}

type earlySession struct {
	id      record.UUID
	waiting map[record.NormalRef]record.Durable
}

// park keeps d, from the session of header, unless held reports its frame; it
// then returns false and the caller goes on with the frame. The frame is looked
// up under the lock take needs, so a frame retained meanwhile finds d.
func (e *earlyDurable) park(header record.ControlHeader, d record.Durable, held func(record.NormalRef) bool) (bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if held(d.Last) {
		return false, nil
	}
	s := e.node[header.Sender.Node]
	if s == nil || s.id != header.Session {
		s = &earlySession{id: header.Session, waiting: map[record.NormalRef]record.Durable{}}
		if e.node == nil {
			e.node = map[record.UUID]*earlySession{}
		}
		e.node[header.Sender.Node] = s
	}
	if _, again := s.waiting[d.Last]; !again && len(s.waiting) >= maxEarlyDurable {
		return false, fmt.Errorf("normalnode: more than %d DURABLE without their frames: %w", maxEarlyDurable, fsapi.Invalid)
	}
	s.waiting[d.Last] = d
	return true, nil
}

// drop forgets what waited on a closed session.
func (e *earlyDurable) drop(session record.UUID) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for node, s := range e.node {
		if s.id == session {
			delete(e.node, node)
		}
	}
}

// take returns and forgets the assertion that waited for ref on header's
// session.
func (e *earlyDurable) take(header record.ControlHeader, ref record.NormalRef) (record.Durable, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.node[header.Sender.Node]
	if s == nil || s.id != header.Session {
		return record.Durable{}, false
	}
	d, ok := s.waiting[ref]
	delete(s.waiting, ref)
	return d, ok
}
