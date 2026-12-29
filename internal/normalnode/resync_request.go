package normalnode

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/ctxlock"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// ResyncRequested is the policy that names Checkpoint for Replica. Already: it was the newest one
// before the request, which wrote nothing.
type ResyncRequested struct {
	Replica    record.UUID
	Checkpoint record.Hash
	Serial     uint64
	Policy     record.NormalRef
	Already    bool
}

// resyncAsk is what a policy is written for: one install of an authority at A, and one replica.
type resyncAsk struct {
	a          record.NormalAuthority
	hash       record.Hash
	generation uint64
	round      *catchUpRound
	replica    record.UUID
}

// RequestResync tells a replica of volume to fetch and install the checkpoint that A published
// last, for an operator. Only A takes it. It appends one BASELINE_REQUIRED policy with reason
// OPERATOR to A's stream; the replica reads that in its copy.
//
// A replica that has confirmed all that the checkpoint covers needs none, and is refused. An
// earlier request for another checkpoint that is not complete is superseded: a file of that one may
// be damaged or gone, so a wait for it might never end. Nothing is written on A's own account.
func (c *CatchUp) RequestResync(ctx context.Context, volume, replica record.UUID) (ResyncRequested, error) {
	if err := ctxlock.Lock(ctx, &c.asking); err != nil {
		return ResyncRequested{}, err
	}
	defer c.asking.Unlock()
	q, err := c.resyncAsk(volume, replica)
	if err != nil {
		return ResyncRequested{}, err
	}
	var got ResyncRequested
	for range requestTries {
		if got, err = c.requestCurrent(ctx, q); !errors.Is(err, errCurrentMoved) {
			break
		}
	}
	return got, err
}

// requestCurrent is one try of RequestResync, for the checkpoint that CURRENT names now.
func (c *CatchUp) requestCurrent(ctx context.Context, q resyncAsk) (ResyncRequested, error) {
	at, ok, err := closurestore.ReadCurrentManifest(ctx, c.journals.backend, q.a.Cluster, q.a.Closure)
	if err != nil {
		return ResyncRequested{}, fmt.Errorf("normalnode: this node's published checkpoint: %w", err)
	}
	if !ok || at.Manifest.Authority != q.hash {
		return ResyncRequested{}, fmt.Errorf("normalnode: this node published no checkpoint under the installed authority: %w", fsapi.NotFound)
	}
	latest, err := c.newestAtA(ctx, q)
	if err != nil {
		return ResyncRequested{}, err
	}
	if latest.names(at.Digest) {
		return latest.requested(true), nil
	}
	if err := c.needsResync(ctx, q, at); err != nil {
		return ResyncRequested{}, err
	}
	// The replica gives up its frames for it, so every byte is read before that.
	h, _, err := storeHolder(ctx, c.journals.backend, q.a)
	if err != nil {
		return ResyncRequested{}, fmt.Errorf("normalnode: checkpoint %x does not read whole: %w", at.Digest[:8], err)
	}
	if h == nil || h.Checkpoint() != at.Digest {
		return ResyncRequested{}, errCurrentMoved
	}
	return c.appendRequest(ctx, q, at)
}

// requestTries is how often RequestResync begins again because the producer published another
// checkpoint while it read the one before.
const requestTries = 5

var errCurrentMoved = fmt.Errorf("normalnode: other checkpoints were published while this node read %d of them; ask again: %w", requestTries, fsapi.Unavailable)

// resyncAsk checks what needs no disk.
func (c *CatchUp) resyncAsk(volume, replica record.UUID) (resyncAsk, error) {
	refuse := func(why string, code fsapi.Errno) (resyncAsk, error) {
		return resyncAsk{}, fmt.Errorf("normalnode: no resync of replica %s: %s: %w", replica, why, code)
	}
	if !c.roles.Resync {
		return refuse("this node takes no such request", fsapi.Unsupported)
	}
	a, hash, generation, ok := c.repl.installedAt()
	r := c.current()
	switch {
	case !ok || r == nil || r.generation != generation || r.receiver == nil:
		return refuse("no catch-up round runs under this install", fsapi.Unavailable)
	case a.Sequencer != c.self:
		return refuse(fmt.Sprintf("this node is not A; ask node %s", a.Sequencer.Node), fsapi.Unavailable)
	case c.repl.auth.Permitted(c.self) == 0:
		return refuse("this node's authority is closed", fsapi.Unavailable)
	case a.Volumes[0].Volume != volume:
		return refuse("the installed authority is of another volume", fsapi.NotFound)
	case replica == c.self.Node:
		return refuse("that is A itself", fsapi.Invalid)
	case !slices.Contains(a.Volumes[0].Replicas, replica):
		return refuse("it is no replica of the volume", fsapi.NotFound)
	}
	return resyncAsk{a: a, hash: hash, generation: generation, round: r, replica: replica}, nil
}

// names reports whether at is a request for d that is not complete. The zero value is none.
func (at policyAt) names(d record.Hash) bool {
	return at.raw != nil && at.p.Policy == record.PolicyBaselineRequired && *at.p.Checkpoint == d
}

func (at policyAt) requested(already bool) ResyncRequested {
	return ResyncRequested{Replica: at.p.Replica, Checkpoint: *at.p.Checkpoint, Serial: at.p.Serial, Policy: at.ref, Already: already}
}

// newestAtA is the newest policy of q's replica, checked, or the zero value.
func (c *CatchUp) newestAtA(ctx context.Context, q resyncAsk) (policyAt, error) {
	if err := ctxlock.Lock(ctx, &c.resync.mu); err != nil {
		return policyAt{}, err
	}
	defer c.resync.mu.Unlock()
	return c.newestAtALocked(ctx, q)
}

func (c *CatchUp) newestAtALocked(ctx context.Context, q resyncAsk) (policyAt, error) {
	latest, err := c.resync.policies.read(ctx, q.round.own.OriginSource)
	if err != nil {
		return policyAt{}, err
	}
	c.follow.requested.note(q.generation, requestsOf(latest, q.a, q.hash))
	at, ok := latest[q.replica]
	if !ok {
		return policyAt{}, nil
	}
	return at, at.checkRequested(q.a, q.hash)
}

// needsResync refuses a replica that has confirmed every stream of the checkpoint at up to its
// cut. What the current launch of the replica reported counts. If A knows nothing of it, or not
// of all, the replica may need it. The round cannot end meanwhile.
func (c *CatchUp) needsResync(ctx context.Context, q resyncAsk, at closurestore.Checkpoint) error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.round != q.round {
		return fmt.Errorf("%w: the catch-up round of this request has ended", ErrNotReady)
	}
	l, known := c.repl.auth.Expected(q.replica)
	if !known {
		return nil
	}
	for _, sc := range at.Manifest.Sources {
		raw := c.transport.table.checkpoint(l, sc.Stream)
		if raw == nil || sc.Last == nil {
			continue
		}
		if f, err := frontierOf(raw); err != nil {
			return err
		} else if f.Durable == sc.Through && f.Durable > 0 && f.Sources[0].Last != *sc.Last {
			return fmt.Errorf("%w: frame %d of origin %s", errOtherHistory, sc.Through, sc.Stream.Origin)
		}
	}
	if has, err := c.replicaConfirmed(ctx, q.round, l, policySuffix(at.Manifest, q.replica)); err != nil || !has {
		return err
	}
	return fmt.Errorf("normalnode: replica %s confirmed all that checkpoint %x covers and needs no resync: %w", q.replica, at.Digest[:8], fsapi.Invalid)
}

// appendRequest writes the policy for the checkpoint at.
func (c *CatchUp) appendRequest(ctx context.Context, q resyncAsk, at closurestore.Checkpoint) (ResyncRequested, error) {
	got, err := c.appendPolicy(ctx, q, func(prev policyAt) (record.ReplicaPolicy, error) {
		p := nextPolicy(q, prev)
		d := at.Digest
		p.Policy, p.Reason, p.Checkpoint, p.Suffix = record.PolicyBaselineRequired, record.PolicyReasonOperator, &d, policySuffix(at.Manifest, q.replica)
		p.Approval = resyncApproval(operatorApproval, q.a, q.hash, q.replica, d, p.Serial)
		return p, nil
	})
	if err != nil {
		return ResyncRequested{}, err
	}
	return got.requested(false), nil
}

// nextPolicy continues the chain of q's replica behind prev, the zero value if there is none.
func nextPolicy(q resyncAsk, prev policyAt) record.ReplicaPolicy {
	p := record.ReplicaPolicy{Authority: q.hash, Volume: q.a.Volumes[0].Volume, Replica: q.replica, Serial: 1}
	if prev.raw != nil {
		ref := prev.ref
		p.Serial, p.Previous = prev.p.Serial+1, &ref
	}
	return p
}

// appendPolicy writes the policy that next makes from the newest one, while no role and no
// checkpoint is appended. Under that lock it asks once more whether the authority is installed
// and open. It may not take the lock of Replication for that: an install holds it while it waits
// for this very journal.
func (c *CatchUp) appendPolicy(ctx context.Context, q resyncAsk, next func(policyAt) (record.ReplicaPolicy, error)) (policyAt, error) {
	k, own := &c.resync, q.round.own
	if err := ctxlock.Lock(ctx, &k.mu); err != nil {
		return policyAt{}, err
	}
	defer k.mu.Unlock()
	if _, err := c.newestAtALocked(ctx, q); err != nil { // most of the reading, before others wait
		return policyAt{}, err
	}
	err := own.Exclusive(ctx, func() error {
		if !c.repl.stillInstalled(q.generation) || c.repl.auth.Permitted(c.self) == 0 {
			return fmt.Errorf("%w: the authority of this policy is not installed any more, or closed", ErrNotReady)
		}
		prev, err := c.newestAtALocked(ctx, q)
		if err != nil {
			return err
		}
		p, err := next(prev)
		if err != nil {
			return err
		}
		raw, err := encodePolicyFrame(own, c.self, p)
		if err != nil {
			return err
		}
		if !c.roles.room.spares(ctx, len(raw)) {
			return fmt.Errorf("%w: the policy of a resync waits for room: %w", ErrWriteFloor, fsapi.NoSpace)
		}
		c.follow.requested.behind()
		// Not cut by ctx: an append that ends in the middle closes the stream until a restart.
		_, err = own.Append(context.WithoutCancel(ctx), raw)
		c.follow.idle.Store(0)
		if err != nil {
			return fmt.Errorf("%w: %w", errPolicyUnsure, err)
		}
		return nil
	})
	if err != nil {
		return policyAt{}, err
	}
	at, err := c.newestAtALocked(context.WithoutCancel(ctx), q)
	if err != nil {
		return policyAt{}, fmt.Errorf("%w: %w", errPolicyUnsure, err)
	}
	return at, nil
}

// errPolicyUnsure: the append began, and the policy may be in the journal.
var errPolicyUnsure = errors.New("normalnode: the policy may be written; ask again to learn it")

var errOtherHistory = errors.New("normalnode: the replica confirmed a frame that this node does not have there, so no policy is written")

// frontierOf decodes a receiver checkpoint.
func frontierOf(raw []byte) (record.NormalFrontier, error) {
	r, err := record.DecodeNormal(raw)
	if err != nil {
		return record.NormalFrontier{}, err
	}
	return receiver.ValidateCheckpoint(r)
}
