package normalnode

import (
	"context"
	"fmt"
	"sync"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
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
// The Ledger it hands the Machine refuses an Install that does not carry the
// current Sequence call's holder token in its context (the Machine passes
// the ctx of its call through to Install), so an Install outside Sequence,
// or from another caller whose context lacks that token, is refused even
// while a Sequence runs; the Machine then poisons, failing closed. Code that
// hands the call's ctx to another goroutine shares the token. The token check
// and the install run as one step under installMu, and Sequence clears its
// token under the same lock before it releases the stream, so an Install
// carrying the token either finishes while its call still holds the stream
// or is refused. The Machine's Network must
// not call back into Place synchronously from inside Sequence: an
// in-process O = A loopback delivers after Sequence returns.
type SerialStream struct {
	mu    *sync.Mutex // the stream lock; a SharedJournal's own, so its other writers wait too
	alloc *sequencer.StreamAllocator
	gate  gateRight // of A's closure, set before its first step (takeGate); nil: nobody is asked

	installMu sync.Mutex   // orders token checks and installs with holder changes
	holder    *holderToken // the running Sequence call's token, under installMu
}

// holderToken identifies one Sequence call; only its address matters.
type holderToken struct{ _ byte }

type holderKey struct{}

// NewSerialStream wraps A's shared stream allocator.
func NewSerialStream(alloc *sequencer.StreamAllocator) (*SerialStream, error) {
	if alloc == nil {
		return nil, fmt.Errorf("normalnode: no stream allocator")
	}
	return &SerialStream{mu: new(sync.Mutex), alloc: alloc}, nil
}

// serialOver is the stream lock and allocator of one role over its journal. A
// SharedJournal has other writers: the role takes that journal's lock and
// reads each position from it.
func serialOver(stream record.OriginStream, next uint64, source *fencedSource) (*SerialStream, error) {
	j, ok := source.source.(*SharedJournal)
	if !ok {
		alloc, err := sequencer.NewStreamAllocator(stream, next, source)
		if err != nil {
			return nil, err
		}
		return NewSerialStream(alloc)
	}
	alloc, err := sequencer.NewSharedStreamAllocator(stream, j.Next, source)
	if err != nil {
		return nil, err
	}
	return &SerialStream{mu: &j.lock, alloc: alloc}, nil
}

// Sequence runs one Machine call with the stream lock held. fn must pass the
// ctx it receives to the Machine, which hands it to the Ledger's Install. A step of A whose
// right is stopped does not run (ErrGateStopped).
func (s *SerialStream) Sequence(ctx context.Context, fn func(ctx context.Context) error) error {
	leave, err := s.hold(ctx, fn)
	leave()
	return err
}

// setHolder waits for an in-flight token Install before changing the holder.
func (s *SerialStream) setHolder(token *holderToken) {
	s.installMu.Lock()
	defer s.installMu.Unlock()
	s.holder = token
}

// Ledger is the sequencer.Ledger to configure the Machine with.
func (s *SerialStream) Ledger() sequencer.Ledger { return serialLedger{s} }

// Stream returns A's stream (origin.SharedStream).
func (s *SerialStream) Stream() record.OriginStream { return s.alloc.Stream() }

// Next returns the next free position (origin.SharedStream).
func (s *SerialStream) Next() uint64 { return s.alloc.Next() }

// Place assigns and places one origin frame under the stream lock
// (origin.SharedStream). On A's stream it takes the right of A; A's own origin has another one
// (ownerStream).
func (s *SerialStream) Place(ctx context.Context, encode func(position uint64) ([]byte, error)) (record.NormalRef, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	leave, err := s.enter()
	if err != nil {
		return record.NormalRef{}, err
	}
	defer leave()
	return s.alloc.Place(ctx, encode)
}

// Admits forwards to the allocator. It takes no lock: the origin's encoder
// calls it from inside Place, the Machine from inside Sequence.
func (s *SerialStream) Admits(frame []byte) error { return s.alloc.Admits(frame) }

// remoteStream is a remote origin's own shared stream. Its grants are in A's
// stream, not in this one, so it must keep room for them (origin.GrantRoom).
type remoteStream struct {
	*SerialStream
	source *fencedSource
}

func (r remoteStream) ExpectGrants(n int) error { return r.source.ExpectGrants(n) }

type serialLedger struct{ s *SerialStream }

func (l serialLedger) Admits(frame []byte) error { return l.s.alloc.Admits(frame) }

// KeepRun forwards sequencer.Reserver. The Machine asks inside Sequence.
func (l serialLedger) KeepRun(room segment.RunRoom) (func(), error) { return l.s.alloc.KeepRun(room) }

func (l serialLedger) Next() uint64 { return l.s.alloc.Next() }

func (l serialLedger) Install(ctx context.Context, ref record.NormalRef, frame []byte) error {
	token, _ := ctx.Value(holderKey{}).(*holderToken)
	l.s.installMu.Lock()
	defer l.s.installMu.Unlock()
	if token == nil || token != l.s.holder {
		return fmt.Errorf("normalnode: sequencer install outside its Sequence call")
	}
	return l.s.alloc.Install(ctx, ref, frame)
}
