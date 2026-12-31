package normalnode

import (
	"fmt"
	"maps"
	"slices"
	"sync"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// maxStreams is how many streams, of all nodes together, a closure checkpoint
// lists (record.ClosureCheckpoint.Sources). With more there is none, and nothing
// is trimmed any more. One replica lifetime may report as many.
const maxStreams = 4096

// progressTable holds the PROGRESS of other nodes (task gb5): for each replica
// lifetime and foreign stream the latest checkpoint frame it reported, as the
// exact bytes of the durable frame in its own stream. Its lock is a leaf: the
// carrier's worker takes it and must not wait there.
type progressTable struct {
	mu     sync.Mutex
	latest map[record.Launch]map[record.OriginStream]progressEntry
	over   map[record.Launch]bool // reported more than maxStreams; see refused
	// older are the checkpoints before the latest one, ascending, at most olderKept of a stream. nil:
	// this node trims nothing and keeps none (keepOlder).
	older map[record.Launch]map[record.OriginStream][]olderCheckpoint
}

// olderCheckpoint is one that a later one of the same lifetime replaced. It stays true: what a
// lifetime has confirmed only grows.
type olderCheckpoint struct {
	durable uint64
	frame   []byte
}

// olderKept is enough to never lose the way: one that lies within the own copy, and two beyond
// it, of which the lower one stays until the copy has reached it.
const olderKept = 3

type progressEntry struct {
	session  record.UUID // the last one that reported it
	own      record.OriginStream
	sequence uint64 // of the frame in own
	durable  uint64
	frame    []byte
	// restart, when not 0, is where the replica asked the creator to start
	// again, by sending one PROGRESS twice on a session. told: the sender knows.
	restart uint64
	told    bool
}

func newProgressTable() *progressTable {
	return &progressTable{latest: map[record.Launch]map[record.OriginStream]progressEntry{}, over: map[record.Launch]bool{}}
}

// take records one PROGRESS that the Authorizer admitted on session: it was
// created by from, on an installed history. One that is no valid checkpoint,
// or goes back below what the same lifetime reported, is refused, which ends the
// session. A stream beyond maxStreams is not: it would come again on every next
// session. It is dropped, so its frames stay owed and nothing of it is trimmed.
func (t *progressTable) take(from record.Launch, session record.UUID, frame []byte) error {
	r, err := record.DecodeNormal(frame)
	if err != nil {
		return err
	}
	f, err := receiver.ValidateCheckpoint(r)
	if err != nil {
		return err
	}
	if r.Creator != from {
		return fmt.Errorf("normalnode: PROGRESS of another launch")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	streams := t.latest[from]
	if streams == nil {
		streams = map[record.OriginStream]progressEntry{}
		t.latest[from] = streams
	}
	old, known := streams[f.Stream]
	switch {
	case !known && len(streams) >= maxStreams:
		t.over[from] = true
		return nil
	case known && r.Stream == old.own && r.Sequence < old.sequence:
		return nil // an older one, again on a new session (own_frames.go)
	case known && f.Durable < old.durable:
		return fmt.Errorf("normalnode: PROGRESS goes back from %d to %d", old.durable, f.Durable)
	}
	e := progressEntry{session: session, own: r.Stream, sequence: r.Sequence, durable: f.Durable, frame: slices.Clone(frame)}
	if known && old.session == session {
		e.restart, e.told = old.restart, old.told
		if r.Stream == old.own && r.Sequence == old.sequence {
			e.restart, e.told = f.Durable+1, false
		}
	}
	streams[f.Stream] = e
	if known && old.durable < e.durable {
		t.replaced(from, f.Stream, olderCheckpoint{old.durable, old.frame})
	}
	return nil
}

// keepOlder turns the older checkpoints on, for a node that trims its copies.
func (t *progressTable) keepOlder() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.older == nil {
		t.older = map[record.Launch]map[record.OriginStream][]olderCheckpoint{}
	}
}

// replaced keeps c. If there are too many the one before c goes: the lower ones are those that
// the own copy reaches first.
func (t *progressTable) replaced(from record.Launch, s record.OriginStream, c olderCheckpoint) {
	if t.older == nil || c.durable == 0 {
		return
	}
	if t.older[from] == nil {
		t.older[from] = map[record.OriginStream][]olderCheckpoint{}
	}
	kept := t.older[from][s]
	if len(kept) == olderKept {
		kept = kept[:olderKept-1]
	}
	t.older[from][s] = append(kept, c)
}

// found keeps c as the lowest older one of from for s. The caller read it from this node's copy
// of from's own stream, after a restart took what was kept here (retention_streams.go). One
// that is not below all that is known says nothing new.
func (t *progressTable) found(from record.Launch, s record.OriginStream, c olderCheckpoint) {
	t.mu.Lock()
	defer t.mu.Unlock()
	newest, known := t.latest[from][s]
	kept := t.older[from][s]
	if t.older == nil || !known || c.durable == 0 || c.durable >= newest.durable || len(kept) > 0 && kept[0].durable <= c.durable {
		return
	}
	if t.older[from] == nil {
		t.older[from] = map[record.OriginStream][]olderCheckpoint{}
	}
	if len(kept) == olderKept {
		kept = kept[:olderKept-1] // the lower ones are those that the own copy reaches first
	}
	t.older[from][s] = append([]olderCheckpoint{{c.durable, slices.Clone(c.frame)}}, kept...)
}

// reached is told how far the own copy of each stream goes, and forgets the older checkpoints
// that a higher one within the copy makes useless.
func (t *progressTable) reached(through func(record.OriginStream) uint64) {
	for _, s := range t.withOlder() {
		end := through(s) // may wait, so without the lock
		t.mu.Lock()
		for from, streams := range t.older {
			if t.latest[from][s].durable <= end {
				delete(streams, s)
			} else if n := lastWithin(streams[s], end); n > 0 {
				streams[s] = slices.Clone(streams[s][n:])
			}
		}
		t.mu.Unlock()
	}
}

func (t *progressTable) withOlder() []record.OriginStream {
	t.mu.Lock()
	defer t.mu.Unlock()
	seen := map[record.OriginStream]bool{}
	for _, streams := range t.older {
		for s := range streams {
			seen[s] = true
		}
	}
	return slices.Collect(maps.Keys(seen))
}

// lastWithin is the index of the highest one of kept that ends at or below end, or -1.
func lastWithin(kept []olderCheckpoint, end uint64) int {
	n := -1
	for i, c := range kept {
		if c.durable <= end {
			n = i
		}
	}
	return n
}

// within returns the highest checkpoint of from for stream that ends at or below end, nil when
// none is known.
func (t *progressTable) within(from record.Launch, stream record.OriginStream, end uint64) []byte {
	t.mu.Lock()
	defer t.mu.Unlock()
	if e, ok := t.latest[from][stream]; ok && e.durable <= end {
		return slices.Clone(e.frame)
	}
	if n := lastWithin(t.older[from][stream], end); n >= 0 {
		return slices.Clone(t.older[from][stream][n].frame)
	}
	return nil
}

// refused names a lifetime that reported more streams than the table takes, else
// it returns nil.
func (t *progressTable) refused(from record.Launch) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.over[from] {
		return nil
	}
	return fmt.Errorf("normalnode: PROGRESS for more than %d streams, the others are dropped: the epoch is at its end", maxStreams)
}

// on returns what from reported for stream on session. A new session starts
// from nothing. A restart is shown until a frame was sent after it.
func (t *progressTable) on(session record.UUID, from record.Launch, stream record.OriginStream) delivery.Progress {
	return t.report(session, from, stream, false)
}

// sent is on for the reply to a frame, and ends a restart. A sender that knew of
// it from on has just made it, and hearing of it again would never get on.
func (t *progressTable) sent(session record.UUID, from record.Launch, stream record.OriginStream) delivery.Progress {
	return t.report(session, from, stream, true)
}

func (t *progressTable) report(session record.UUID, from record.Launch, stream record.OriginStream, sent bool) delivery.Progress {
	t.mu.Lock()
	defer t.mu.Unlock()
	e, ok := t.latest[from][stream]
	if !ok || e.session != session {
		return delivery.Progress{}
	}
	p := delivery.Progress{Checkpoint: slices.Clone(e.frame), Received: e.durable}
	if e.restart == 0 {
		return p
	}
	if !sent || !e.told {
		p.HoleAt = e.restart
	}
	e.told = true
	if sent {
		e.restart = 0
	}
	t.latest[from][stream] = e
	return p
}

// checkpoint returns the exact checkpoint frame from last reported for stream
// on any session, nil when none. It is durable at from, so it outlives the
// session.
func (t *progressTable) checkpoint(from record.Launch, stream record.OriginStream) []byte {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Clone(t.latest[from][stream].frame)
}

// durable is how far from has stream by its latest checkpoint, 0 without one.
func (t *progressTable) durable(from record.Launch, stream record.OriginStream) uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.latest[from][stream].durable
}

// keep forgets every lifetime that wanted refuses.
func (t *progressTable) keep(wanted func(record.Launch) bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for l := range t.latest {
		if !wanted(l) {
			delete(t.latest, l)
			delete(t.over, l)
			delete(t.older, l)
		}
	}
}
