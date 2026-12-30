package normalnode

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// The resync that an operator asks for (RoleConfig.Resync; Checkpoints E3 and E5, "Policy
// driver"). A writes a policy when it is asked (resync_request.go) and the way back when the
// replica is there (resync_complete.go). This is the replica's part, and what both share.
//
// Everything runs beside the steps (resync_run.go), one run at a time.

// resyncFollow is what those runs keep from one to the next. A run ends before the next one
// begins, also over the end of a round, so the plain fields need no lock.
type resyncFollow struct {
	generation uint64        // the round that until belongs to
	until      time.Time     // nothing is tried again before, since the last run failed
	pause      time.Duration // zero is policyRecheck; only tests set it
	retired    bool          // RetireResync ended well since the last install of this lifetime
	mend       time.Time     // A mends nothing again before

	// failed are the replicas whose completion failed at A, in the round of generation. Each waits
	// for itself.
	failed map[record.UUID]failedReplica

	// away: the last fetch from A got no answer, since no connection to it runs yet or it ended.
	away atomic.Bool
	// requested is for A's holder (stage_requested.go).
	requested requestedStages
	// idle is the round in which A found no request outstanding (completeResyncs). A request
	// comes from another goroutine and resets it.
	idle atomic.Uint64
}

// Both approvals are domain-separated digests of what the policy says, so every reader can
// compute them again (spec E3). They bind; they are no signature.
const (
	operatorApproval = "HOMELABFS-RESYNC-OPERATOR-1\x00"
	completeApproval = "HOMELABFS-RESYNC-COMPLETE-1\x00"
)

// resyncApproval binds a policy to its replica and serial under the authority hash. named is the
// checkpoint of an operator's request, and of its completion the frame that was completed.
func resyncApproval(domain string, a record.NormalAuthority, hash record.Hash, replica record.UUID, named record.Hash, serial uint64) (out record.Hash) {
	h := sha256.New()
	_, _ = h.Write([]byte(domain))
	volume := a.Volumes[0].Volume
	for _, part := range [][]byte{a.Cluster[:], volume[:], replica[:], hash[:], named[:]} {
		_, _ = h.Write(part)
	}
	_ = binary.Write(h, binary.BigEndian, serial)
	h.Sum(out[:0])
	return out
}

var errResyncPolicy = errors.New("normalnode: the newest policy of this replica is not one that a resync on request writes")

// checkRequested refuses a policy that is not a request of an operator or the completion of one
// under a, whose hash is hash, or that does not continue its chain.
func (at policyAt) checkRequested(a record.NormalAuthority, hash record.Hash) error {
	p := at.p
	why := "it asks for something else"
	switch {
	case at.broken:
		why = "its chain is broken"
	case p.Authority != hash || p.Volume != a.Volumes[0].Volume || at.ref.Creator != a.Sequencer:
		why = "it is of another authority"
	case p.Policy == record.PolicyBaselineRequired && p.Reason == record.PolicyReasonOperator && p.Checkpoint != nil:
		if p.Approval == resyncApproval(operatorApproval, a, hash, p.Replica, *p.Checkpoint, p.Serial) {
			return nil
		}
		why = "its approval does not match"
	case p.Policy == record.PolicyIncremental && p.Reason == record.PolicyReasonResyncComplete && p.Previous != nil:
		if p.Approval == resyncApproval(completeApproval, a, hash, p.Replica, p.Previous.SHA256, p.Serial) {
			return nil
		}
		why = "its approval does not match"
	}
	return fmt.Errorf("%w: replica %s, serial %d at frame %d: %s", errResyncPolicy, p.Replica, p.Serial, at.ref.Sequence, why)
}

// followResync starts this node's part of a resync on request, if none runs and the last one did
// not just fail: a step comes each second, and a try may read a whole checkpoint.
func (c *CatchUp) followResync(ctx context.Context, r *catchUpRound, a record.NormalAuthority, hash record.Hash) {
	f := &c.follow
	if r.receiver == nil || r.resync != nil && !r.resync.over() || f.generation == r.generation && time.Now().Before(f.until) {
		return
	}
	if f.generation != r.generation {
		f.failed = nil
	}
	f.generation, f.until = r.generation, time.Time{}
	c.runResync(ctx, r, func(ctx context.Context) error {
		if c.self.Node != a.Sequencer.Node {
			return f.pauses(ctx, c.fetchRequested(ctx, r, a, hash))
		}
		if time.Now().After(f.mend) && c.mendInstalled(ctx, r) != nil { // from a time as a replica
			f.mend = time.Now().Add(f.wait(false))
		}
		return c.completeResyncs(ctx, r, a, hash)
	})
}

// pauses keeps this node's whole part from another try for a while if err is a failure.
func (f *resyncFollow) pauses(ctx context.Context, err error) error {
	if err != nil && ctx.Err() == nil && !errors.Is(err, receiver.ErrNotPermitted) {
		f.until = time.Now().Add(f.wait(errors.Is(err, receiver.ErrNoHolder) && f.away.Load()))
	}
	return err
}

// awayRecheck is for how long a replica does not try again when it could not ask A at all. That is
// no fault of a checkpoint and a try costs little (installRequested).
const awayRecheck = 2 * time.Second

func (f *resyncFollow) wait(away bool) time.Duration {
	pause := policyRecheck
	if f.pause != 0 {
		pause = f.pause
	}
	if away {
		pause = min(pause, awayRecheck)
	}
	return pause
}

// fetchRequested is the part of a replica. First it ends an install that was cut off behind its
// first changed copy, whatever the newest policy is: such a copy takes no frame, and one of them
// may be the copy of A's journal. If that fails, a newer checkpoint can still replace it. The same
// goes for an installed checkpoint that does not read: what is ordered comes first, and without
// that the damaged files are written again from the stage.
func (c *CatchUp) fetchRequested(ctx context.Context, r *catchUpRound, a record.NormalAuthority, hash record.Hash) error {
	finished, unfinished := r.receiver.FinishResync(ctx, c.stageRoom)
	if ctx.Err() != nil || errors.Is(unfinished, receiver.ErrNotPermitted) {
		return unfinished
	}
	installed, err := c.installRequested(ctx, r, a, hash)
	if installed {
		unfinished = nil
	} else if ctx.Err() == nil {
		unfinished = errors.Join(unfinished, c.mendInstalled(ctx, r))
	}
	if unfinished != nil {
		c.follow.away.Store(false) // that try was expensive
	}
	if finished || installed {
		c.follow.retired = false
	}
	if err := errors.Join(unfinished, err); err != nil || c.follow.retired {
		return err
	}
	return c.retireStages(ctx, r)
}

// installRequested fetches and installs the checkpoint of the newest policy for this node. false:
// there is nothing to install.
func (c *CatchUp) installRequested(ctx context.Context, r *catchUpRound, a record.NormalAuthority, hash record.Hash) (bool, error) {
	at, ok, err := c.resync.newestForSelf(ctx, r.receiver, a, c.self.Node)
	if err != nil || !ok {
		return false, err
	}
	if err := at.checkRequested(a, hash); err != nil || at.p.Policy != record.PolicyBaselineRequired {
		return false, err
	}
	d := *at.p.Checkpoint
	got, installed, err := r.receiver.InstalledWithin(ctx, receiver.InstalledRecheck)
	if ctx.Err() != nil || err == nil && installed && got == d {
		return false, ctx.Err()
	}
	if bad, damaged := r.receiver.InstalledBroken(); damaged && bad == d {
		return false, nil // mendInstalled is next
	} else if err != nil && !damaged {
		return false, err
	}
	// installFrom looks at what this disk has, for nothing if A is away.
	if err := c.reachHolder(ctx, a); err != nil {
		return false, err
	}
	if err := c.installFrom(ctx, r, a, at.raw, d); err != nil {
		return false, fmt.Errorf("normalnode: checkpoint %x of policy %d: %w", d[:8], at.p.Serial, err)
	}
	return true, nil
}

// mendInstalled writes the damaged files of the installed checkpoint again, if there are any.
func (c *CatchUp) mendInstalled(ctx context.Context, r *catchUpRound) error {
	mended, err := r.receiver.MendInstalled(ctx, c.stageRoom)
	if ctx.Err() == nil && (mended || err != nil) {
		c.o.Report("installed checkpoint", record.UUID{}, err)
	}
	return err
}

// retireStages removes the stages that the installed checkpoint replaced, once in a lifetime and
// behind each install. It holds no lock that a step or a frame needs.
func (c *CatchUp) retireStages(ctx context.Context, r *catchUpRound) error {
	got, err := r.receiver.RetireResync(ctx)
	if err != nil {
		return fmt.Errorf("normalnode: superseded resync stages stay for now: %w", err)
	}
	c.follow.retired = true
	var kept error
	for _, k := range got.Kept {
		kept = errors.Join(kept, fmt.Errorf("normalnode: the superseded stage of checkpoint %x stays: %w", k.Checkpoint, k.Reason))
	}
	c.o.Report("superseded resync stages", record.UUID{}, kept)
	return nil
}
