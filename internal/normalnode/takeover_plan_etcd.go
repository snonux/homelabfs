package normalnode

// The check of F3 for a takeover plan (task ad5, T3): etcd has a policy, a grant and an
// activation for exactly the authority that is installed, and what it would reserve next is above.
// Without that a takeover could begin beside another one, or give an epoch a second time. The
// check is that of the controller of an attempt (T9), so that a plan says what it will.

import (
	"context"
	"fmt"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// planEtcd is what etcd has for the volume; nil is a key that is not there. With err nothing
// of it is known.
type planEtcd struct {
	err         error
	policy      *coord.Snapshot
	grant       *coord.Allocation
	activation  *coord.ActivationRecord
	reservation *coord.ReservationRecord
	changed     bool // the policy, between the first read and the last
}

func readPlanEtcd(ctx context.Context, attempts participant.Attempts, volume record.UUID) planEtcd {
	reader, ok := attempts.(PlanReader)
	if !ok {
		return planEtcd{err: fmt.Errorf("%w: this node has no client for etcd", coord.ErrUnavailable)}
	}
	e := takeover.ReadEtcd(ctx, reader, volume)
	return planEtcd{err: e.Err, policy: e.Policy, grant: e.Grant, activation: e.Activation, reservation: e.Reservation, changed: e.Changed}
}

func (e planEtcd) found() takeover.Etcd {
	return takeover.Etcd{Err: e.err, Policy: e.policy, Grant: e.grant, Activation: e.activation, Reservation: e.reservation, Changed: e.changed}
}

// nextEpoch is what coord.Client.Reserve would give, zero if it would give none.
func (e planEtcd) nextEpoch(volume record.UUID) uint64 {
	epoch, _ := e.found().Next(volume)
	return epoch
}

func (f planFacts) etcdBlocks(l *planLines) {
	e := f.etcd.found()
	for _, b := range e.Blocks(f.authority, f.hash, f.registry) {
		l.add(b.Name, b.Needs, "%s", b.Reason)
	}
	if r := e.Live(); e.Err == nil && r != nil { // nobody else may have the next epoch already
		l.add(BlockAttempt, "let that attempt go on, or give it up as its operator", "attempt %s has the volume reserved with epoch %d", r.Attempt, r.History.Epoch)
	}
}
