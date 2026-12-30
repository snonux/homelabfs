package normalnode

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/ctxlock"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// The way back (Checkpoints E5, "Policy driver"). A request is complete once the present launch
// of the replica confirmed, for every stream of the policy's suffix, all that the checkpoint
// covers, and of A's own stream the policy itself. The proof is what a trim rests on too: the
// checkpoints of that launch, durable frames of its own stream, whose exact bytes PROGRESS
// brings. A restarted A reads the request in its journal and gets them again with the next
// session. It does not wait for them in its copy of the replica's stream: checkpoints alone are
// not sent there while the replica writes nothing else.
//
// E5's CURRENT also wants every owed tail reached. A cannot tell that of a moment: the tails grow
// with each write. From the policy on, the ordinary lag rules cover what comes behind it.

// completeResyncs is A's part of a resync on request: it writes INCREMENTAL for each replica
// whose request is complete. In a round where none is outstanding it reads nothing again: only
// this node writes policies here, and a request resets idle.
func (c *CatchUp) completeResyncs(ctx context.Context, r *catchUpRound, a record.NormalAuthority, hash record.Hash) error {
	f := &c.follow
	if f.idle.Load() == r.generation {
		return nil
	}
	outstanding, errs, err := c.outstanding(ctx, r, a, hash)
	if err != nil {
		return f.pauses(ctx, err)
	}
	for _, at := range outstanding {
		q := resyncAsk{a: a, hash: hash, generation: r.generation, round: r, replica: at.p.Replica}
		if last := f.failed[q.replica]; time.Now().Before(last.until) {
			errs = append(errs, last.err)
			continue
		}
		delete(f.failed, q.replica)
		if err := c.completeResync(ctx, q, at); err != nil {
			err = fmt.Errorf("normalnode: the end of the resync of replica %s: %w", q.replica, err)
			errs = append(errs, err)
			if f.failed == nil {
				f.failed = map[record.UUID]failedReplica{}
			}
			f.failed[q.replica] = failedReplica{until: time.Now().Add(f.wait(false)), err: err}
		}
	}
	return errors.Join(errs...)
}

// failedReplica is a replica that A does not look at again before until. The others go on.
type failedReplica struct {
	until time.Time
	err   error // reported meanwhile
}

// outstanding are the requests that are not complete. A policy that nobody of these wrote is one
// of errs and stops that replica only. err stops all: the journal does not read.
func (c *CatchUp) outstanding(ctx context.Context, r *catchUpRound, a record.NormalAuthority, hash record.Hash) (out []policyAt, errs []error, err error) {
	// A request that comes now waits, and then resets idle. One that reads the journal now can take
	// long, and the end of the round does not wait for it.
	if err := ctxlock.Lock(ctx, &c.resync.mu); err != nil {
		return nil, nil, err
	}
	defer c.resync.mu.Unlock()
	latest, err := c.resync.policies.read(ctx, r.own.OriginSource)
	if err != nil {
		if ctx.Err() == nil {
			c.follow.requested.note(r.generation, nil)
		}
		return nil, nil, err
	}
	c.follow.requested.note(r.generation, requestsOf(latest, a, hash))
	for _, replica := range a.Volumes[0].Replicas {
		at, ok := latest[replica]
		if !ok {
			continue
		}
		if err := at.checkRequested(a, hash); err != nil {
			errs = append(errs, err)
		} else if at.p.Policy == record.PolicyBaselineRequired {
			out = append(out, at)
		}
	}
	if len(out) == 0 && len(errs) == 0 {
		c.follow.idle.Store(r.generation)
	}
	return out, errs, nil
}

// completeResync writes INCREMENTAL behind at if the replica is there.
func (c *CatchUp) completeResync(ctx context.Context, q resyncAsk, at policyAt) error {
	l, ok := c.repl.auth.Expected(q.replica)
	if !ok {
		return nil // not seen since this node started
	}
	want := append(slices.Clone(at.p.Suffix), record.StreamStart{Stream: at.ref.Stream, Start: at.ref.Sequence + 1})
	if done, err := c.replicaConfirmed(ctx, q.round, l, want); err != nil || !done {
		return err
	}
	_, err := c.appendPolicy(ctx, q, func(prev policyAt) (record.ReplicaPolicy, error) {
		if prev.ref != at.ref {
			return record.ReplicaPolicy{}, errSuperseded
		}
		p := nextPolicy(q, prev)
		p.Policy, p.Reason = record.PolicyIncremental, record.PolicyReasonResyncComplete
		p.Approval = resyncApproval(completeApproval, q.a, q.hash, q.replica, at.ref.SHA256, p.Serial)
		return p, nil
	})
	if errors.Is(err, errSuperseded) {
		return nil // the next run looks at that one
	}
	return err
}

var errSuperseded = errors.New("normalnode: a later policy was written meanwhile")

// replicaConfirmed reports whether the launch l confirmed each stream of want below its start.
func (c *CatchUp) replicaConfirmed(ctx context.Context, r *catchUpRound, l record.Launch, want []record.StreamStart) (bool, error) {
	for _, w := range want {
		if w.Start <= 1 {
			continue
		}
		raw := c.transport.table.checkpoint(l, w.Stream)
		if raw == nil {
			return false, nil
		}
		f, err := frontierOf(raw)
		if err != nil || f.Durable < w.Start-1 {
			return false, err
		}
		if err := c.agrees(ctx, r, f); err != nil {
			return false, err
		}
	}
	return true, nil
}

// agrees compares the last frame that a replica confirmed with what this node has of that stream.
// A frame that this node does not have yet, or not any more, is no contradiction.
func (c *CatchUp) agrees(ctx context.Context, r *catchUpRound, f record.NormalFrontier) error {
	if f.Durable == 0 {
		return nil
	}
	src := r.sourceOf(f.Stream)
	if src == nil || f.Durable < suffixBase(src) || f.Durable >= src.Next() {
		return nil
	}
	if _, err := src.Read(ctx, f.Sources[0].Last); err != nil {
		if f.Durable < suffixBase(src) { // a trim took it meanwhile
			return nil
		}
		return fmt.Errorf("%w: frame %d of origin %s: %w", errOtherHistory, f.Durable, f.Stream.Origin, err)
	}
	return nil
}

// sourceOf is this node's own stream or copy s, or nil without a usable one.
func (r *catchUpRound) sourceOf(s record.OriginStream) *segment.OriginSource {
	if s == r.own.Stream() {
		return r.own.OriginSource
	}
	for _, j := range r.earlier {
		if s == j.Stream() {
			return j.OriginSource
		}
	}
	if src, err := r.receiver.Copy(s); err == nil {
		return src
	}
	return nil
}
