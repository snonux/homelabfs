package sequencer

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// ErrStreamGated reports that A's shared stream had an uncertain sync. No
// further frame is placed by either role until recovery reopens the stream.
var ErrStreamGated = errors.New(errPrefix + ": shared stream gated")

// Source is A's durable origin stream. Append returns only after the frame
// and its whole contiguous prefix are synced. segment.ErrNoRoom refuses the
// frame before anything is written; any other error is uncertain.
// *segment.OriginSource satisfies it.
type Source interface {
	Append(ctx context.Context, frame []byte) (record.NormalRef, error)
}

// Admitter is a Source or Ledger that can say beforehand that it has no room
// for a frame, with segment.ErrNoRoom.
type Admitter interface {
	Admits(frame []byte) error
}

// StreamAllocator is the sequencer's shared stream allocator (R10 first cut).
// A's one origin stream carries the frames A creates as sequencer (grants,
// selection certificates and, as M for a remote origin, acceptances) and, in
// the owner-origin case O = A, the frames A creates as origin (fragment,
// choice, result, barrier). The sequencer installs a frame it encoded at
// Next; the origin role hands Place an encoder, so its position is assigned
// under the allocator's lock. The allocator accepts only the exact next
// position, so the stream stays contiguous whichever role writes. The
// sequencer side still encodes at Next before Install, outside the lock: an
// origin Place in between makes the install stale, it is refused unwritten
// and the Machine poisons. The R11 wiring serializes the Machine's encode and
// Install against the origin's Place: normalnode.SerialStream runs every
// Machine call under the stream lock that Place also takes.
//
// It is a Ledger for the Machine and a shared stream for origin.Config.Shared.
// Each placement is synced before it returns, so a grant is durable on A
// before the Machine sends it. That is option (a) of G-13, which the owner
// decided on 2026-12-26 (Replication-protocol, "Decision 2 (G-13)"): a
// successor decides a slot whose origin's disk is gone by A's certificate, and
// that is sound only if A's journal has every grant and certificate that led
// to an answer (Transactions part 10, item 2). No change may move this sync
// behind the send. A refused
// frame writes nothing and gates nothing, also when the source has no room for
// it; a failed sync gates the allocator.
//
// Nothing constructs it by default: it is off until a caller configures it.
type StreamAllocator struct {
	mu     sync.Mutex
	stream record.OriginStream
	next   uint64
	last   func() uint64 // the source's own next position, or nil
	source Source
	gated  atomic.Pointer[error] // set once, under mu; Admits reads it without
}

// NewStreamAllocator binds A's stream whose next free position is next.
func NewStreamAllocator(stream record.OriginStream, next uint64, source Source) (*StreamAllocator, error) {
	if source == nil || next == 0 || !stream.Journal.Valid() || !stream.Origin.Valid() {
		return nil, reject(fsapi.Invalid, "incomplete shared stream")
	}
	return &StreamAllocator{stream: stream, next: next, source: source}, nil
}

// NewSharedStreamAllocator is NewStreamAllocator for a source that others
// append to as well (receiver checkpoints, release frames): next reads the
// source's own next position, so their frames never make this one stale. The
// caller holds the stream's lock from Next, or the encoding of a frame, until
// the frame is placed.
func NewSharedStreamAllocator(stream record.OriginStream, next func() uint64, source Source) (*StreamAllocator, error) {
	if next == nil {
		return nil, reject(fsapi.Invalid, "incomplete shared stream")
	}
	s, err := NewStreamAllocator(stream, 1, source)
	if err != nil {
		return nil, err
	}
	s.last = next
	return s, nil
}

// Stream returns the one stream this allocator places frames in.
func (s *StreamAllocator) Stream() record.OriginStream { return s.stream }

// Admits returns segment.ErrNoRoom when the source would refuse frame before
// writing it, and the gate's error once the stream is gated, full or not: no
// trim helps then. It takes no lock, so an encoder that Place runs may call
// it. A source that cannot tell admits every frame.
func (s *StreamAllocator) Admits(frame []byte) error {
	if gated := s.gated.Load(); gated != nil {
		return *gated
	}
	if a, ok := s.source.(Admitter); ok {
		return a.Admits(frame)
	}
	return nil
}

// Next returns the next free position.
func (s *StreamAllocator) Next() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.position()
}

// position is Next with s.mu held.
func (s *StreamAllocator) position() uint64 {
	if s.last != nil {
		s.next = s.last()
	}
	return s.next
}

// Install places one sequencer frame whose ref the caller already computed.
func (s *StreamAllocator) Install(ctx context.Context, ref record.NormalRef, frame []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.place(ctx, &ref, frame)
	return err
}

// Append places one frame already encoded at Next. A frame another writer
// placed meanwhile makes it stale, and it is refused unwritten; an origin
// sharing the stream uses Place instead.
func (s *StreamAllocator) Append(ctx context.Context, frame []byte) (record.NormalRef, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.place(ctx, nil, frame)
}

// Place assigns the next position under the allocator's lock: it calls
// encode with that position and places the frame encode returns, so no other
// frame can take the position between encoding and placement. This is how
// A's origin role (O = A) writes. An encode error is returned as is and
// writes nothing. The encoded frame is still checked like any other: a frame
// for another stream or another position is refused unwritten, and a sync
// whose result differs from the frame gates the allocator.
func (s *StreamAllocator) Place(ctx context.Context, encode func(position uint64) ([]byte, error)) (record.NormalRef, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if gated := s.gated.Load(); gated != nil {
		return record.NormalRef{}, *gated
	}
	frame, err := encode(s.position())
	if err != nil {
		return record.NormalRef{}, err
	}
	return s.place(ctx, nil, frame)
}

// place checks and syncs one frame at the next position; s.mu is held.
func (s *StreamAllocator) place(ctx context.Context, want *record.NormalRef, frame []byte) (record.NormalRef, error) {
	if gated := s.gated.Load(); gated != nil {
		return record.NormalRef{}, *gated
	}
	ref, err := record.NormalReference(frame)
	s.position()
	switch {
	case err != nil:
		return record.NormalRef{}, reject(fsapi.Invalid, "frame does not decode")
	case want != nil && *want != ref:
		return record.NormalRef{}, reject(fsapi.Invalid, "ref differs from the frame bytes")
	case ref.Stream != s.stream:
		return record.NormalRef{}, reject(fsapi.Invalid, "frame for another stream")
	case ref.Sequence != s.next:
		return record.NormalRef{}, reject(fsapi.Invalid, fmt.Sprintf("frame at position %d, next is %d", ref.Sequence, s.next))
	}
	got, err := s.source.Append(ctx, frame)
	if err == nil && got != ref {
		err = fmt.Errorf("source returned %+v, want %+v", got, ref)
	}
	if errors.Is(err, segment.ErrNoRoom) {
		// Nothing was written: the position stays free, the stream open.
		return record.NormalRef{}, fmt.Errorf("%s: position %d: %w", errPrefix, s.next, err)
	}
	if err != nil {
		err = fmt.Errorf("%w: uncertain sync at position %d: %v", ErrStreamGated, s.next, err)
		s.gated.Store(&err)
		return record.NormalRef{}, err
	}
	s.next++
	return ref, nil
}
