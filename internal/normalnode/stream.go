package normalnode

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// SerialStream serializes A's two writers of its one origin stream (the
// R11 duty in the sequencer.StreamAllocator comment). The Machine encodes a
// frame at Ledger.Next and installs it later in the same call; the origin
// role (O = A) places frames through Place. Every Machine call runs inside
// Sequence, which holds the stream lock across that whole call, and Place
// takes the same lock, so no origin frame can take a position between the
// Machine's encode and its Install.
//
// The Ledger it hands the Machine refuses Install outside Sequence (the
// Machine then poisons, failing closed). The Machine's Network must not call
// back into Place synchronously from inside Sequence: an in-process O = A
// loopback delivers after Sequence returns.
type SerialStream struct {
	mu     sync.Mutex
	alloc  *sequencer.StreamAllocator
	inside atomic.Bool
}

// NewSerialStream wraps A's shared stream allocator.
func NewSerialStream(alloc *sequencer.StreamAllocator) (*SerialStream, error) {
	if alloc == nil {
		return nil, fmt.Errorf("normalnode: no stream allocator")
	}
	return &SerialStream{alloc: alloc}, nil
}

// Sequence runs one Machine call with the stream lock held.
func (s *SerialStream) Sequence(fn func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inside.Store(true)
	defer s.inside.Store(false)
	return fn()
}

// Ledger is the sequencer.Ledger to configure the Machine with.
func (s *SerialStream) Ledger() sequencer.Ledger { return serialLedger{s} }

// Stream returns A's stream (origin.SharedStream).
func (s *SerialStream) Stream() record.OriginStream { return s.alloc.Stream() }

// Next returns the next free position (origin.SharedStream).
func (s *SerialStream) Next() uint64 { return s.alloc.Next() }

// Place assigns and places one origin frame under the stream lock
// (origin.SharedStream).
func (s *SerialStream) Place(ctx context.Context, encode func(position uint64) ([]byte, error)) (record.NormalRef, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.alloc.Place(ctx, encode)
}

type serialLedger struct{ s *SerialStream }

func (l serialLedger) Next() uint64 { return l.s.alloc.Next() }

func (l serialLedger) Install(ctx context.Context, ref record.NormalRef, frame []byte) error {
	if !l.s.inside.Load() {
		return fmt.Errorf("normalnode: sequencer install outside the stream lock")
	}
	return l.s.alloc.Install(ctx, ref, frame)
}
