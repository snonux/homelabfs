package normalnode

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// resyncMemory is what driveReplicaResync keeps from one step to the next, so
// that a step in which nothing changed reads neither a journal nor an artifact
// again. It is in RAM only: a new lifetime reads everything once. The zero
// value is ready.
type resyncMemory struct {
	mu       sync.Mutex
	policies policyScan
	checked  checkedCheckpoint
}

// policyScan is where the scan of one journal ended, with the latest policy of
// each replica until there. It depends on the frames of src from base on and
// on nothing else, so not on the round or the authority either.
type policyScan struct {
	src    *segment.OriginSource
	base   uint64
	cur    *segment.OriginCursor
	latest map[record.UUID]policyAt
}

type policyAt struct {
	raw []byte
	ref record.NormalRef
	p   record.ReplicaPolicy
}

// read returns the latest policy of each replica in the suffix of src. The
// caller must not change the map.
//
// It goes on from the last call, since the frames of an open source never
// change and new ones only come behind them. It starts from scratch for
// another source, which a copy has after a resync install or in another round;
// after a trim, which can only move the base up; and after any error. A policy
// below the base counts as none.
func (s *policyScan) read(ctx context.Context, src *segment.OriginSource) (map[record.UUID]policyAt, error) {
	// The base first: a trim that runs beside this call is seen by the next one.
	if base := suffixBase(src); s.src != src || s.base != base {
		cur, err := src.Cursor(ctx, nil)
		if err != nil {
			return nil, err
		}
		*s = policyScan{src: src, base: base, cur: cur, latest: map[record.UUID]policyAt{}}
	}
	for {
		frame, ref, err := s.cur.Next(ctx)
		if errors.Is(err, io.EOF) {
			return s.latest, nil
		}
		if err == nil {
			err = s.take(frame, ref)
		}
		if err != nil {
			*s = policyScan{}
			return nil, err
		}
	}
}

func (s *policyScan) take(frame []byte, ref record.NormalRef) error {
	rec, err := record.DecodeNormal(frame)
	if err != nil {
		return err
	}
	if p, ok := rec.Payload.(record.ReplicaPolicy); ok {
		s.latest[p.Replica] = policyAt{raw: frame, ref: ref, p: p}
	}
	return nil
}

// suffixBase is the first sequence of the suffix of src.
func suffixBase(src *segment.OriginSource) uint64 {
	if as := src.Anchors(); len(as) > 0 {
		return as[len(as)-1].First
	}
	return 1
}

// policyRecheck is for how long the outcome of reading a whole checkpoint
// counts while a policy for it is due. That is expensive and a step comes each
// second, but a damaged file may be mended.
const policyRecheck = time.Minute

// checkedCheckpoint is the checkpoint of A's store that was read whole last.
type checkedCheckpoint struct {
	d   record.Hash
	at  time.Time
	err error
}

// whole reports whether every byte of d is on this disk as d names it. false
// without an error: the store names another checkpoint by now.
func (k *checkedCheckpoint) whole(ctx context.Context, b segment.Backend, a record.NormalAuthority, d record.Hash) (bool, error) {
	if k.d == d && time.Since(k.at) < policyRecheck {
		return k.err == nil, k.err
	}
	h, _, err := storeHolder(ctx, b, a)
	if ctx.Err() != nil {
		return false, ctx.Err() // says nothing about the files
	}
	if err != nil {
		*k = checkedCheckpoint{d: d, at: time.Now(), err: err}
		return false, err
	}
	if h == nil {
		return false, nil
	}
	*k = checkedCheckpoint{d: h.Checkpoint(), at: time.Now()}
	return k.d == d, nil
}

// policyForSelf is the policy that the copy of A's journal has for this node,
// with its checkpoint, or nil.
func (k *resyncMemory) policyForSelf(ctx context.Context, rcv *receiver.Receiver, a record.NormalAuthority, self record.UUID, policy replicaCapacity) ([]byte, record.Hash, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	src := copyOf(rcv, a, a.Sequencer.Node)
	if src == nil {
		return nil, record.Hash{}, nil
	}
	latest, err := k.policies.read(ctx, src)
	if err != nil {
		return nil, record.Hash{}, err
	}
	got, ok := latest[self]
	if !ok || got.p.Policy != record.PolicyBaselineRequired || got.p.Checkpoint == nil {
		return nil, record.Hash{}, nil
	}
	if got.p.Authority != policy.authority || got.p.Reason != record.PolicyReasonCapacity || got.p.Approval != policy.digest {
		return nil, record.Hash{}, errors.New("normalnode: checkpoint policy differs from the installed capacity policy")
	}
	return got.raw, *got.p.Checkpoint, nil
}
