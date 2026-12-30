package normalnode

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// resyncMemory is what driveReplicaResync keeps from one step to the next: how
// far it read A's journal or the copy of it, and for A why it writes no policy
// now. So a step in which nothing changed reads no frame again. A reads the
// artifacts of its checkpoint only while a policy for it is due. B's readbacks
// of the installed one are remembered elsewhere (receiver.InstalledReadback)
// and come again. It is in RAM only: a new lifetime reads everything once. The
// zero value is ready.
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
	// broken: it, or one before it, does not continue the one before that.
	broken bool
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
		at := policyAt{raw: frame, ref: ref, p: p}
		at.broken = !at.continues(s.latest[p.Replica], s.base)
		s.latest[p.Replica] = at
	}
	return nil
}

// continues reports whether at is the next policy of its chain behind old, the zero value if the
// journal, which begins at base, has none. The first policy behind a trim cannot be judged.
// REASSERT, which nobody writes, does not count.
func (at policyAt) continues(old policyAt, base uint64) bool {
	switch {
	case at.p.Reason == record.PolicyReasonReassert || old.broken:
		return false
	case old.raw != nil:
		return at.p.Previous != nil && *at.p.Previous == old.ref && at.p.Serial == old.p.Serial+1
	}
	return base > 1 || at.p.Previous == nil
}

// suffixBase is the first sequence of the suffix of src.
func suffixBase(src *segment.OriginSource) uint64 {
	if as := src.Anchors(); len(as) > 0 {
		return as[len(as)-1].First
	}
	return 1
}

// policyRecheck is for how long A does not try again to write a policy for a
// checkpoint after it failed: reading that whole is expensive and a step comes
// each second, but a damaged file may be mended, and a full journal gets room.
const policyRecheck = time.Minute

// checkedCheckpoint is the checkpoint of A's store that was read last. With an
// error it is the pause after a failure. Without one it was whole and no policy
// was tried since: the store had moved on to it from the one that the step
// asked for.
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
	at, ok, err := closurestore.ReadCurrentManifest(ctx, b, a.Cluster, a.Closure)
	if err == nil && ok {
		ok, err = wholeStored(ctx, b, a, at)
	}
	if ctx.Err() != nil {
		return false, ctx.Err() // says nothing about the files
	}
	if err != nil {
		*k = checkedCheckpoint{d: d, at: time.Now(), err: err}
		return false, err
	}
	if !ok {
		return false, nil
	}
	*k = checkedCheckpoint{d: at.Digest, at: time.Now()}
	return k.d == d, nil
}

// used notes how the writing of the policies for d ended, for which d was read
// whole. That readback counts for them alone. If they failed, d is read again
// before the next try, and not at once.
func (k *checkedCheckpoint) used(d record.Hash, err error) {
	*k = checkedCheckpoint{}
	if err != nil {
		*k = checkedCheckpoint{d: d, at: time.Now(), err: fmt.Errorf("%w (checkpoint %x): %v", errPolicyPause, d[:8], err)}
	}
}

// errPolicyPause does not wrap the failure: this step tried nothing.
var errPolicyPause = fmt.Errorf("normalnode: no policy is written for up to %s, since the last try failed", policyRecheck)

// policyForSelf is the policy that the copy of A's journal has for this node,
// with its checkpoint, or nil. A copy that is there and cannot be read is an
// error: it says nothing about the policy.
func (k *resyncMemory) policyForSelf(ctx context.Context, rcv *receiver.Receiver, a record.NormalAuthority, self record.UUID, policy replicaCapacity) ([]byte, record.Hash, error) {
	got, ok, err := k.newestForSelf(ctx, rcv, a, self)
	if err != nil {
		return nil, record.Hash{}, err
	}
	if !ok || got.p.Policy != record.PolicyBaselineRequired || got.p.Checkpoint == nil {
		return nil, record.Hash{}, nil
	}
	if got.p.Authority != policy.authority || got.p.Reason != record.PolicyReasonCapacity || got.p.Approval != policy.digest {
		return nil, record.Hash{}, errors.New("normalnode: checkpoint policy differs from the installed capacity policy")
	}
	return got.raw, *got.p.Checkpoint, nil
}

// newestForSelf is the newest policy for this node in its copy of A's journal, if there is one.
func (k *resyncMemory) newestForSelf(ctx context.Context, rcv *receiver.Receiver, a record.NormalAuthority, self record.UUID) (policyAt, bool, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	src := copyOf(rcv, a, a.Sequencer.Node)
	if src == nil {
		var err error
		if src, err = rcv.ReopenCopy(ctx, a.Sequencer.Node); err != nil || src == nil {
			return policyAt{}, false, err
		}
	}
	latest, err := k.policies.read(ctx, src)
	got, ok := latest[self]
	return got, ok, err
}
