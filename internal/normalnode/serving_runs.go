package normalnode

// Transactions at a node that serves (T6 slice 6f-2, task ad5;
// docs/spec/Takeover/14-the-rights-of-a-serving-node.md, "The transaction service"). What the
// service writes hangs on the lock that it runs under (streamLock); this file has the rest: who
// wakes it and B's roles, what A says to B once it is stopped, and what B says of its RAM.

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/ctxlock"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/participant"
)

// admitAll takes all of rights until leave is called, or none. None at all asks nobody.
func admitAll(rights []*fence.Participant) (leave func(), err error) {
	var taken []func()
	leave = func() {
		for _, done := range taken {
			done()
		}
	}
	for _, r := range rights {
		done, err := r.Admit()
		if err != nil {
			leave()
			return func() {}, fmt.Errorf("%w: %w", ErrGateStopped, err)
		}
		taken = append(taken, done)
	}
	return leave, nil
}

// watchRights ends the service as soon as a takeover stops one of its rights, also if no message
// and no call comes any more. The gate goes first, without a lock: a transaction that waits for
// the word of a cache domain has the stream lock.
func (r *closureRuns) watchRights() {
	if len(r.rights) == 0 {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.unwatch = cancel
	for _, right := range r.rights {
		go func() {
			select {
			case <-right.Stopped():
				r.gate.Close()
				r.service.Recheck()
				r.sweep() // K2: a stopped A is swept here too, for not every node looks by the clock
			case <-ctx.Done():
			}
		}()
	}
}

// stoppedWait is the restartWait of a role that still stands, whose service a takeover ended
// while a transaction had the view, or nil. One that had failed before the stop is as dead (C60):
// its gate stays shut for good. It does not wait for a step of A.
func (s *roleState) stoppedWait(authority record.Hash) *restartWait {
	s.mu.Lock()
	c := s.closure
	s.mu.Unlock()
	if c == nil || c.hash != authority || c.runs == nil {
		return nil
	}
	r := c.runs
	id, commit, why := r.service.Left()
	if why == nil || !errors.Is(why, ErrGateStopped) && !r.rightStopped() {
		return nil
	}
	return &restartWait{authority: authority, id: id, commit: commit}
}

// rightStopped tells whether a takeover stopped a right that the service needs.
func (r *closureRuns) rightStopped() bool {
	return slices.ContainsFunc(r.rights, func(p *fence.Participant) bool {
		select {
		case <-p.Stopped():
			return true
		default:
			return false
		}
	})
}

// lockedOrder is orderwire.Config.Locked on A. A stopped A takes no word of B and repeats
// nothing. That is no error, which would end the session that B copies A's stream over.
func (c *closure) lockedOrder(ctx context.Context, step func() error) error {
	err := c.serial.Sequence(ctx, func(context.Context) error { return step() })
	if errors.Is(err, ErrGateStopped) {
		return nil
	}
	return err
}

// memoryRight is orderwire.Config.Right on B, or nil at a node without rights.
func (s *roleState) memoryRight(hash record.Hash) func() (func(), error) {
	if s.cfg.rights == nil {
		return nil
	}
	return func() (func(), error) { return s.order.repl.partnerRight(hash) }
}

// stopOfMemory is B's right as the memory, nil at a node without rights, or an error if a node
// with rights has none.
func (s *roleState) stopOfMemory(hash record.Hash) (*fence.Participant, error) {
	if s.cfg.rights == nil {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rights[hash].of(fence.PartnerMemory)
}

// watchMemory ends B's roles as soon as a takeover stops their right, until the next install or
// reset. A hears it at once and grants no run any more; else it would hear it with the next grant,
// whose slot then stays open and holds up the writes of all.
func (s *roleState) watchMemory(right *fence.Participant, p *KeptPartner) {
	if right == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.unwatch()
	ctx, cancel := context.WithCancel(context.Background())
	s.order.unwatch = cancel
	go func() {
		select {
		case <-right.Stopped():
			p.stop(ctx)
		case <-ctx.Done():
		}
	}()
}

// stop ends B's roles for a takeover, and says so to A, each time.
func (p *KeptPartner) stop(ctx context.Context) {
	_ = p.Locked(ctx, func() error {
		p.Stop()
		p.lost(p.Known())
		return nil
	})
}

// memoryStopped reports whether B's right under hash is refused now.
func (r *Replication) memoryStopped(hash record.Hash) bool {
	leave, err := r.partnerRight(hash)
	if err == nil {
		leave()
	}
	return err != nil
}

// unwatch ends watchMemory. The caller has s.mu.
func (s *roleState) unwatch() {
	if s.order.unwatch != nil {
		s.order.unwatch()
		s.order.unwatch = nil
	}
}

// Holds reports whether B's roles under the authority with hash ever kept a slot, or lost what
// they kept.
func (k *KeptPartners) Holds(hash record.Hash) bool {
	held, _ := k.holdsWithin(context.Background(), hash)
	return held
}

// holdsWithin is Holds for a caller that waits for a step of B no longer than ctx.
func (k *KeptPartners) holdsWithin(ctx context.Context, hash record.Hash) (bool, error) {
	k.mu.Lock()
	p := k.kept[hash]
	k.mu.Unlock()
	if p == nil {
		return false, nil
	}
	if err := ctxlock.Lock(ctx, &p.lock); err != nil {
		return false, err
	}
	defer p.lock.Unlock()
	return p.Holds(), nil
}

// partnerLedger is the ledger of a node with B's roles for runs. Their acceptances are frames of
// this node, and they are in RAM only.
type partnerLedger struct {
	streamLedger
	kept *KeptPartners
}

// Preserve implements participant.Ledger. It says that the RAM of a role that kept a slot is
// lost: nothing here makes it durable, so no asker may count on it (C56).
func (l partnerLedger) Preserve(ctx context.Context) ([]record.NormalRef, participant.RAM, error) {
	refs, ram, err := l.streamLedger.Preserve(ctx)
	if err != nil {
		return nil, 0, err
	}
	hash, err := record.NormalAuthorityHash(l.authority)
	if err != nil {
		return nil, 0, err
	}
	held, err := l.kept.holdsWithin(ctx, hash)
	if err != nil {
		return nil, 0, err
	}
	if held {
		return refs, participant.RAMLost, nil
	}
	return refs, ram, nil
}
