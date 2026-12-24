package normalnode

import (
	"fmt"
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
}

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
	case known && f.Durable < old.durable:
		return fmt.Errorf("normalnode: PROGRESS goes back from %d to %d", old.durable, f.Durable)
	case known && r.Stream == old.own && r.Sequence < old.sequence:
		return nil // an older frame of the same coverage
	}
	e := progressEntry{session: session, own: r.Stream, sequence: r.Sequence, durable: f.Durable, frame: slices.Clone(frame)}
	if known && old.session == session {
		e.restart, e.told = old.restart, old.told
		if r.Stream == old.own && r.Sequence == old.sequence {
			e.restart, e.told = f.Durable+1, false
		}
	}
	streams[f.Stream] = e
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

// keep forgets every lifetime that wanted refuses.
func (t *progressTable) keep(wanted func(record.Launch) bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for l := range t.latest {
		if !wanted(l) {
			delete(t.latest, l)
			delete(t.over, l)
		}
	}
}
