package takeover

// What etcd has to have before D2 (F3 and F12 of the design): a policy, a grant and an activation
// for exactly the authority that is to end, and counters that are above. A plan asks the same
// (normalnode.TakeoverPlan), so that both give one answer.

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Reader reads etcd, each call with a quorum.
type Reader interface {
	GetPolicy(context.Context) (coord.Snapshot, error)
	Observe(context.Context, fsapi.UUID) (coord.Observation, error)
	GetReservation(context.Context, fsapi.UUID) (coord.ReservationRecord, error)
}

// Etcd is what etcd has for one volume; nil is a key that is not there. With Err nothing of it is
// known.
type Etcd struct {
	Err         error
	Store       uint64 // etcd's own ID (coord.Observation)
	Policy      *coord.Snapshot
	Grant       *coord.Allocation
	Activation  *coord.ActivationRecord
	Reservation *coord.ReservationRecord
	Changed     bool // the policy, between the first read and the last
}

// ReadEtcd makes four reads, each with a quorum. Grant and activation are of one revision. The policy
// is read before and behind them: an emergency that began between would be missed, and the facts be of no one moment.
func ReadEtcd(ctx context.Context, reader Reader, volume record.UUID) (e Etcd) {
	before, err := readPolicy(ctx, reader)
	if err != nil {
		return Etcd{Err: err}
	}
	found, err := reader.Observe(ctx, volume)
	if err != nil {
		return Etcd{Err: fmt.Errorf("grant and activation: %w", err)}
	}
	e.Store, e.Grant, e.Activation = found.Store, found.Grant, found.Activation
	reservation, err := reader.GetReservation(ctx, volume)
	if err == nil {
		e.Reservation = &reservation
	} else if !errors.Is(err, coord.ErrNotFound) {
		return Etcd{Err: fmt.Errorf("reservation: %w", err)}
	}
	if e.Policy, err = readPolicy(ctx, reader); err != nil {
		return Etcd{Err: err}
	}
	e.Changed = (before == nil) != (e.Policy == nil) || before != nil && before.Revision != e.Policy.Revision
	return e
}

// readPolicy is nil if there is none.
func readPolicy(ctx context.Context, reader Reader) (*coord.Snapshot, error) {
	policy, err := reader.GetPolicy(ctx)
	switch {
	case errors.Is(err, coord.ErrNotFound):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("policy: %w", err)
	}
	return &policy, nil
}

// Next is what coord.Client.Reserve would give: one above everything that etcd has. It is
// zero if there is no policy to begin from, or no number left.
func (e Etcd) Next(volume record.UUID) (epoch, term uint64) {
	if e.Policy == nil {
		return 0, 0
	}
	above := func(h cluster.History) { epoch, term = max(epoch, h.Epoch), max(term, h.CoordinatorTerm) }
	for _, v := range e.Policy.Policy.Registry.Volumes {
		if v.ID == volume {
			above(v.History)
		}
	}
	if epoch == 0 {
		return 0, 0
	}
	if e.Grant != nil {
		above(e.Grant.Grant.History)
	}
	if e.Reservation != nil {
		above(e.Reservation.Reservation.History)
	}
	return epoch + 1, term + 1 // 0 after the last one
}

const (
	needsRegister = "register this first authority in etcd with the operator's command for it; it writes policy, grant and activation at once"
	needsPerson   = "a person: find out which of the two is right before anything is written"
)

// Blocks is what stands in etcd against ending the authority hash, for nodes whose registry has that
// revision. An attempt that has the volume is not among it: see Live.
func (e Etcd) Blocks(a record.NormalAuthority, hash record.Hash, registry uint64) []Line {
	var l lines
	if e.Err != nil {
		l.unread(e.Err)
		return l
	}
	if e.Changed {
		l.add(BlockEtcdChanged, "do it again; it passes", "the policy in etcd changed while this plan read grant and activation")
	}
	if e.Policy == nil {
		l.add(BlockNoPolicy, needsRegister, "etcd has no policy of this cluster")
	} else {
		l.policy(e.Policy.Policy, a, registry)
	}
	l.records(e, a, hash)
	v := a.Volumes[0]
	if next, _ := e.Next(v.Volume); e.Policy != nil && next <= v.Epoch {
		l.add(BlockEpoch, "a person: etcd is older than the authority, so nothing that it gives can be trusted", "a reservation would get epoch %d, and the authority has %d", next, v.Epoch)
	}
	return l
}

func (l *lines) unread(err error) {
	name, needs := BlockEtcdRead, "a person: see to that record in etcd"
	switch {
	case errors.Is(err, coord.ErrDenied):
		name, needs = BlockEtcdDenied, "see to the rights in etcd of the user that this certificate names. "+RestartCost
	case noAnswer(err):
		name, needs = BlockEtcdAnswer, "bring etcd back; without a quorum nothing is reserved"
	}
	l.add(name, needs, "etcd: %v", err)
}

func noAnswer(err error) bool {
	return errors.Is(err, coord.ErrUnavailable) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
}

func (l *lines) policy(p coord.Policy, a record.NormalAuthority, registry uint64) {
	if p.Mode != coord.Normal {
		l.add(BlockEmergency, "end the emergency first", "the policy in etcd has mode %q", p.Mode)
	}
	if p.Registry.Revision != registry {
		l.add(BlockRegistry, "a person: find out which of the two is wrong; "+noRaise, "the policy has registry revision %d, this node has %d", p.Registry.Revision, registry)
	}
	admitted := admittedBy(p)
	set := sameNodes(admitted, a.Admitted) || hasSpare(admitted, a.Admitted)
	for _, v := range a.Volumes {
		i := slices.IndexFunc(p.Registry.Volumes, func(w cluster.Volume) bool { return w.ID == v.Volume })
		if i < 0 {
			l.add(BlockPolicyVolume, needsPerson, "the policy in etcd does not have volume %s", v.Volume)
			continue
		}
		w := p.Registry.Volumes[i]
		if w.History.Generation != a.RecoveryGeneration {
			l.add(BlockGeneration, needsPerson, "the policy has recovery generation %s, the authority %s", w.History.Generation, a.RecoveryGeneration)
		}
		var members []record.UUID
		for _, m := range w.Members {
			members = append(members, m.Node)
		}
		set = set && (sameNodes(members, v.Replicas) || copyMoved(admitted, members, a, v))
	}
	if !set {
		l.add(BlockSet, "none: the first version does not change the set of nodes", "the nodes of the policy are not those of the authority")
	}
}

func admittedBy(p coord.Policy) (admitted []record.UUID) {
	for _, n := range p.Registry.Nodes {
		if n.Admission == cluster.Admitted {
			admitted = append(admitted, n.ID)
		}
	}
	return admitted
}

// hasSpare: the policy has one node more than the three of the authority. Its place is prepared, and it has no right before an authority admits it
// (docs/design/Fourth-node.md, slice 5).
func hasSpare(policy, authority []record.UUID) bool {
	return len(authority) == 3 && len(policy) == 4 && !slices.ContainsFunc(authority, func(n record.UUID) bool { return !slices.Contains(policy, n) })
}

// copyMoved: a takeover gave the copy of one node to the fourth one (Command.CopyTo). The policy names the nodes of the first authority, and nothing changes
// it. What holds then is that all of them are admitted in both.
func copyMoved(policy, members []record.UUID, a record.NormalAuthority, v record.NormalVolume) bool {
	known := func(n record.UUID) bool { return slices.Contains(policy, n) && slices.Contains(a.Admitted, n) }
	return record.TakenOver(a) && len(a.Admitted) == 4 && len(members) == len(v.Replicas) &&
		!slices.ContainsFunc(slices.Concat(members, v.Replicas), func(n record.UUID) bool { return !known(n) })
}

func sameNodes(a, b []record.UUID) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	byBytes := func(x, y record.UUID) int { return slices.Compare(x[:], y[:]) }
	slices.SortFunc(a, byBytes)
	slices.SortFunc(b, byBytes)
	return slices.Equal(a, b)
}

// First reports whether the authority can be one that nothing came before.
func First(a record.NormalAuthority) bool {
	return record.FirstAuthority(a)
}

// succeeded: etcd has an authority activated that a takeover made of the one of this hash. No later attempt can end that again.
func (l *lines) succeeded(e Etcd, hash record.Hash) bool {
	if e.Activation == nil {
		return false
	}
	x, old := e.Activation.Activation, hex.EncodeToString(hash[:])
	if x.Authority == old || !slices.Contains(x.Lineage, old) {
		return false
	}
	l.add(BlockSucceeded, "go on with that one: no takeover of the old authority can be made any more. "+RestartCost, "attempt %s activated authority %s in place of this one", x.Attempt, x.Authority)
	return true
}

// records compares grant and activation with the authority. Both come from one write.
func (l *lines) records(e Etcd, o record.NormalAuthority, hash record.Hash) {
	if l.succeeded(e, hash) {
		return
	}
	g, a, v := e.Grant, e.Activation, o.Volumes[0]
	needs := needsRegister
	if !First(o) {
		needs = "a person: etcd lost records or was restored from an old copy; never write them again by hand"
		if g == nil || a == nil {
			l.add(BlockNotFirst, needs, "manifest version %d and epoch %d say that the authority is not the first one, but etcd has no grant or no activation for it", o.ManifestVersion, v.Epoch)
		}
	}
	if g == nil {
		l.add(BlockNoGrant, needs, "etcd has no grant for volume %s", v.Volume)
	} else if to := (record.Launch{Node: g.Grant.Owner, Incarnation: g.Grant.Incarnation}); to != o.Sequencer {
		l.add(BlockGrant, needsPerson, "the grant is for node %s, launch %s, and A of the authority is node %s, launch %s", to.Node, to.Incarnation, o.Sequencer.Node, o.Sequencer.Incarnation)
	} else if h := g.Grant.History; h.Epoch != v.Epoch || h.Configuration != v.Configuration || h.Generation != o.RecoveryGeneration {
		l.add(BlockGrant, needsPerson, "the grant has epoch %d and configuration %s, the authority epoch %d and configuration %s", h.Epoch, h.Configuration, v.Epoch, v.Configuration)
	}
	if a == nil {
		l.add(BlockNoActivation, needs, "etcd has no activation for volume %s", v.Volume)
	} else if x := a.Activation; x.Authority != hex.EncodeToString(hash[:]) || record.Launch(x.Sequencer) != o.Sequencer || record.Launch(x.Partner) != o.OwnerPartner {
		l.add(BlockActivation, needsPerson, "etcd has authority %s activated, this node has %x", x.Authority, hash[:])
	}
	if g != nil && a != nil && g.Revision != a.Revision {
		l.add(BlockTwoWrites, needsPerson, "the grant is of revision %d and the activation of %d, but one write makes both", g.Revision, a.Revision)
	}
}

// Live is the reservation of an attempt that did not become the active authority, nil if there is
// none.
func (e Etcd) Live() *coord.Reservation {
	r, a := e.Reservation, e.Activation
	if r == nil || a != nil && a.Activation.Attempt == r.Reservation.Attempt {
		return nil
	}
	return &r.Reservation
}
