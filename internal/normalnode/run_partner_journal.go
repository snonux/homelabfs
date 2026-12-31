package normalnode

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"slices"
	"sync"

	"git.buetow.org/homelabfs/internal/ctxlock"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/recovery/survey"
)

// What B kept in memory goes into its own journal before its report for a takeover
// (docs/spec/Transactions/16-the-takeover-of-a-daemon.md, item 3; r15 slice 7a). survey.Kept reads it.

// keptSet is the seal of B on its way there. It is taken once, so each attempt goes on with the same one.
type keptSet struct {
	mu     sync.Mutex
	taken  bool
	next   record.PartnerKept // the next record to write, without its frame
	frames [][]byte           // of the places from next on
}

// errKeptEnd: only a new start can tell how far the set came, and that start has lost the memory.
var errKeptEnd = errors.New("normalnode: what this node kept in memory of the sequencer's work is not whole in its journal")

// forReport ends B's roles under the authority with hash for good. ok is false if this launch has none, or lost what they
// kept: then there is no set.
func (k *KeptPartners) forReport(ctx context.Context, hash record.Hash) (s *keptSet, ok bool, err error) {
	p := k.of(hash)
	if p == nil {
		return nil, false, nil
	}
	if err := ctxlock.Lock(ctx, &p.set.mu); err != nil {
		return nil, false, err
	}
	defer p.set.mu.Unlock()
	if p.set.taken {
		return &p.set, true, nil
	}
	frames, err := k.sealWithin(ctx, hash)
	if errors.Is(err, origintxn.ErrLost) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return &p.set, true, p.set.take(hash, frames)
}

// take puts the frames in the order of their digests: the roles give them in none.
func (s *keptSet) take(hash record.Hash, frames [][]byte) error {
	if uint64(len(frames)) >= math.MaxUint32 {
		return fmt.Errorf("%w: %d frames in memory", survey.ErrTooLarge, len(frames))
	}
	sums := make(map[*byte]record.Hash, len(frames))
	for _, raw := range frames {
		if len(raw) == 0 || len(raw) > record.MaxKeptFrame {
			return fmt.Errorf("%w: a frame of %d bytes in memory", survey.ErrTooLarge, len(raw))
		}
		sums[&raw[0]] = sha256.Sum256(raw)
	}
	frames = slices.Clone(frames)
	slices.SortFunc(frames, func(x, y []byte) int { a, b := sums[&x[0]], sums[&y[0]]; return bytes.Compare(a[:], b[:]) })
	s.frames = slices.CompactFunc(frames, bytes.Equal)
	s.next = record.PartnerKept{Authority: hash, Set: record.PartnerSet(hash, s.frames), Of: uint32(len(s.frames)), Place: 1}
	s.taken = true
	return nil
}

// write hands on what is not written yet, in its order, and lets go of each frame that is. The caller has mu.
func (s *keptSet) write(put func(record.PartnerKept) error) error {
	for s.next.Place <= s.next.Of+1 {
		p := s.next
		if !p.Closes() {
			p.Frame = s.frames[0]
		}
		if err := put(p); err != nil {
			return fmt.Errorf("%w: %d of %d frames: %w", errKeptEnd, s.next.Place-1, s.next.Of, err)
		}
		if !p.Closes() {
			s.frames = s.frames[1:]
		}
		s.next.Place++
	}
	return nil
}

// keepsOf takes what this launch kept as the partner. No report is made before all of it is in the journal (endWork), so the
// report does not call it lost.
func (r *nodeReport) keepsOf(ctx context.Context, partners *KeptPartners, hash record.Hash) error {
	set, ok, err := partners.forReport(ctx, hash)
	if ok {
		r.kept, r.lostRAM = set, false
	}
	return err
}

// keep makes the set durable in the journal of this launch, before that takes no more work. A repeat goes on where the last call
// ended: an append of which nobody knows how it ended closes the journal until a restart.
func (r *nodeReport) keep(ctx context.Context) error {
	if r.kept == nil {
		return nil
	}
	if err := ctxlock.Lock(ctx, &r.kept.mu); err != nil {
		return err
	}
	defer r.kept.mu.Unlock()
	j, err := r.journals.Journal(ctx, r.own())
	if err != nil {
		return err
	}
	return j.Exclusive(ctx, func() error {
		return r.kept.write(func(p record.PartnerKept) error {
			now := r.now()
			raw, err := record.EncodeNormal(record.NormalRecord{Stream: r.own(), Sequence: j.Next(), Operation: authorityID(p.Authority, "what the partner kept"), Creator: r.self,
				Observed: record.Time{Seconds: now.Unix(), Nanoseconds: uint32(now.Nanosecond())}, Payload: p})
			if err == nil {
				_, err = j.Append(ctx, raw)
			}
			return err
		})
	})
}
