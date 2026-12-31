package normalnode

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"

	"git.buetow.org/homelabfs/internal/ctxlock"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// SharedJournals is the Journals of a node whose own streams have more writers
// than its roles (task gb5): a Receiver appends its checkpoints there and a
// trim its release frames. A directory may have only one open source, so it
// keeps each stream's rolling source open for the whole lifetime and gives
// every role, install and other writer the same one.
type SharedJournals struct {
	backend segment.Backend
	limits  segment.OriginLimits
	// installed is when the checkpoint that a resync installed on backend was read whole.
	installed receiver.InstalledReadback
	cuts      atomic.Bool // Node.takesCuts
	frames    ownJournals

	mu    sync.Mutex // held while a source opens
	open  map[record.OriginStream]*SharedJournal
	ended map[record.OriginStream]bool // EndWork; the streams without their journals
}

// NewSharedJournals opens nothing.
func NewSharedJournals(backend segment.Backend, limits segment.OriginLimits) *SharedJournals {
	return &SharedJournals{backend: backend, limits: limits, open: map[record.OriginStream]*SharedJournal{}}
}

// Shared returns s: other Journals over it name it so to the catch-up.
func (s *SharedJournals) Shared() *SharedJournals { return s }

// SharedJournal is one open stream. Append, and every append through the
// embedded source, needs its lock: the roles take it as their stream lock
// (SerialStream), everybody else runs inside Exclusive.
type SharedJournal struct {
	*segment.OriginSource
	stream record.OriginStream
	lock   sync.Mutex
	frames *ownJournals
}

// Append is that of the source, and notes the first frame of the stream.
func (j *SharedJournal) Append(ctx context.Context, frame []byte) (record.NormalRef, error) {
	ref, err := j.OriginSource.Append(ctx, frame)
	if err == nil && j.frames != nil {
		j.frames.begins(ref)
	}
	return ref, err
}

// Stream returns the stream.
func (j *SharedJournal) Stream() record.OriginStream { return j.stream }

// Exclusive runs fn while every other append to the stream waits. fn must not
// call a role, whose calls take the same lock.
func (j *SharedJournal) Exclusive(ctx context.Context, fn func() error) error {
	j.lock.Lock()
	defer j.lock.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	return fn()
}

// exclusiveWithin is Exclusive for a caller that waits for the lock no longer than ctx. It gets the lock only at a moment when
// nobody has it, so beside writers that go on it can wait for all of its time: it is for a node that stopped.
func (j *SharedJournal) exclusiveWithin(ctx context.Context, fn func() error) error {
	if err := ctxlock.Lock(ctx, &j.lock); err != nil {
		return err
	}
	defer j.lock.Unlock()
	return fn()
}

// Journal returns the open journal of stream, creating it when it does not
// exist. After an uncertain append it refuses the stream until the next
// lifetime: only a full open may decide what such a write left. It waits for
// another open and for a running append no longer than ctx.
func (s *SharedJournals) Journal(ctx context.Context, stream record.OriginStream) (*SharedJournal, error) {
	if err := ctxlock.Lock(ctx, &s.mu); err != nil {
		return nil, err
	}
	defer s.mu.Unlock()
	if j := s.open[stream]; j != nil {
		broken, err := j.ErrWithin(ctx)
		if err != nil {
			return nil, err
		}
		if broken != nil {
			return nil, fmt.Errorf("normalnode: this journal is closed until a restart: %w", broken)
		}
		return j, nil
	}
	if err := makeOriginDirectory(ctx, s.backend, stream); err != nil {
		return nil, err
	}
	src, err := segment.OpenRollingOriginSource(ctx, s.backend, stream, s.limits)
	if err != nil {
		return nil, err
	}
	if s.ended[withoutJournal(stream)] {
		if err := src.EndWork(ctx); err != nil {
			return nil, err
		}
	}
	j := &SharedJournal{OriginSource: src, stream: stream, frames: &s.frames}
	s.open[stream] = j
	return j, nil
}

// EndWork ends the work of node's own streams under a, open or not yet, for the life of this launch
// (segment.OriginSource.EndWork). It waits for each append that runs, no longer than ctx.
func (s *SharedJournals) EndWork(ctx context.Context, a record.NormalAuthority, node record.UUID) error {
	if err := ctxlock.Lock(ctx, &s.mu); err != nil {
		return err
	}
	defer s.mu.Unlock()
	if s.ended == nil {
		s.ended = map[record.OriginStream]bool{}
	}
	for _, v := range a.Volumes {
		s.ended[record.OriginStream{Cluster: a.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: node}] = true
	}
	for stream, j := range s.open {
		if s.ended[withoutJournal(stream)] {
			if err := j.EndWork(ctx); err != nil {
				return err
			}
		}
	}
	return nil
}

// workEnded is whether EndWork was asked for stream in this launch.
func (s *SharedJournals) workEnded(ctx context.Context, stream record.OriginStream) (bool, error) {
	if err := ctxlock.Lock(ctx, &s.mu); err != nil {
		return false, err
	}
	defer s.mu.Unlock()
	return s.ended[withoutJournal(stream)], nil
}

func withoutJournal(s record.OriginStream) record.OriginStream {
	s.Journal = record.UUID{}
	return s
}

// Open implements Journals.
func (s *SharedJournals) Open(ctx context.Context, stream record.OriginStream) (origin.Source, uint64, error) {
	j, err := s.Journal(ctx, stream)
	if err != nil {
		return nil, 0, err
	}
	return j, j.Next(), nil
}
