package normalnode

// The check of F3 for a takeover plan (task ad5, T3): etcd has a policy, a grant and an
// activation for exactly the authority that is installed, and what it would reserve next is above.
// Without that a takeover could begin beside another one, or give an epoch a second time.

import (
	"context"
	"encoding/hex"
	"errors"
	"slices"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
)

const (
	needsRegister = "register this first authority in etcd with the operator's command for it; it writes policy, grant and activation at once"
	needsPerson   = "a person: find out which of the two is right before anything is written"
)

func (f planFacts) etcdBlocks(l *planLines) {
	if err := f.etcd.err; err != nil {
		name, needs := BlockEtcdRead, "a person: see to that record in etcd"
		switch {
		case errors.Is(err, coord.ErrDenied):
			name, needs = BlockEtcdDenied, "see to the etcd certificate of this daemon and its rights"
		case errors.Is(err, coord.ErrUnavailable), errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
			name, needs = BlockEtcdAnswer, "bring etcd back; without a quorum nothing is reserved"
		}
		l.add(name, needs, "etcd: %v", err)
		return
	}
	if f.etcd.changed {
		l.add(BlockEtcdChanged, "make the plan again", "the policy in etcd changed while this plan read grant and activation")
	}
	if f.etcd.policy == nil {
		l.add(BlockNoPolicy, needsRegister, "etcd has no policy of this cluster")
	} else {
		f.policyBlocks(l, f.etcd.policy.Policy)
	}
	f.recordBlocks(l)
	f.epochBlocks(l)
}

func (f planFacts) policyBlocks(l *planLines, p coord.Policy) {
	if p.Mode != coord.Normal {
		l.add(BlockEmergency, "end the emergency first", "the policy in etcd has mode %q", p.Mode)
	}
	if p.Registry.Revision != f.registry {
		l.add(BlockRegistry, "bring the registry file of this node and the policy to one revision", "the policy has registry revision %d, this node has %d", p.Registry.Revision, f.registry)
	}
	var admitted []record.UUID
	for _, n := range p.Registry.Nodes {
		if n.Admission == cluster.Admitted {
			admitted = append(admitted, n.ID)
		}
	}
	set := sameNodes(admitted, f.authority.Admitted)
	for _, v := range f.authority.Volumes {
		i := slices.IndexFunc(p.Registry.Volumes, func(w cluster.Volume) bool { return w.ID == v.Volume })
		if i < 0 {
			l.add(BlockPolicyVolume, needsPerson, "the policy in etcd does not have volume %s", v.Volume)
			continue
		}
		w := p.Registry.Volumes[i]
		if w.History.Generation != f.authority.RecoveryGeneration {
			l.add(BlockGeneration, needsPerson, "the policy has recovery generation %s, the authority %s", w.History.Generation, f.authority.RecoveryGeneration)
		}
		var members []record.UUID
		for _, m := range w.Members {
			members = append(members, m.Node)
		}
		set = set && sameNodes(members, v.Replicas)
	}
	if !set {
		l.add(BlockSet, "none: the first version does not change the set of nodes", "the nodes of the policy are not those of the authority")
	}
}

func sameNodes(a, b []record.UUID) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	byBytes := func(x, y record.UUID) int { return slices.Compare(x[:], y[:]) }
	slices.SortFunc(a, byBytes)
	slices.SortFunc(b, byBytes)
	return slices.Equal(a, b)
}

// first reports whether the authority can be one that nothing came before.
func (f planFacts) first() bool {
	return f.authority.ManifestVersion == 1 && !slices.ContainsFunc(f.authority.Volumes, func(v record.NormalVolume) bool { return v.Epoch != 1 })
}

// recordBlocks compares grant and activation with the authority. Both come from one write.
func (f planFacts) recordBlocks(l *planLines) {
	g, a, v := f.etcd.grant, f.etcd.activation, f.authority.Volumes[0]
	needs := needsRegister
	if !f.first() {
		needs = "a person: etcd lost records or was restored from an old copy; never write them again by hand"
		if g == nil || a == nil {
			l.add(BlockNotFirst, needs, "manifest version %d and epoch %d say that the authority is not the first one, but etcd has no grant or no activation for it", f.authority.ManifestVersion, v.Epoch)
		}
	}
	if g == nil {
		l.add(BlockNoGrant, needs, "etcd has no grant for volume %s", v.Volume)
	} else if to := (record.Launch{Node: g.Grant.Owner, Incarnation: g.Grant.Incarnation}); to != f.authority.Sequencer {
		l.add(BlockGrant, needsPerson, "the grant is for node %s, launch %s, and A of the authority is node %s, launch %s", to.Node, to.Incarnation, f.authority.Sequencer.Node, f.authority.Sequencer.Incarnation)
	} else if h := g.Grant.History; h.Epoch != v.Epoch || h.Configuration != v.Configuration || h.Generation != f.authority.RecoveryGeneration {
		l.add(BlockGrant, needsPerson, "the grant has epoch %d and configuration %s, the authority epoch %d and configuration %s", h.Epoch, h.Configuration, v.Epoch, v.Configuration)
	}
	if a == nil {
		l.add(BlockNoActivation, needs, "etcd has no activation for volume %s", v.Volume)
	} else if x := a.Activation; x.Authority != hex.EncodeToString(f.hash[:]) || record.Launch(x.Sequencer) != f.authority.Sequencer || record.Launch(x.Partner) != f.authority.OwnerPartner {
		l.add(BlockActivation, needsPerson, "etcd has authority %s activated, this node has %x", x.Authority, f.hash[:])
	}
	if g != nil && a != nil && g.Revision != a.Revision {
		l.add(BlockTwoWrites, needsPerson, "the grant is of revision %d and the activation of %d, but one write makes both", g.Revision, a.Revision)
	}
}

// epochBlocks: the next epoch has to be above, and nobody else may have it already.
func (f planFacts) epochBlocks(l *planLines) {
	v := f.authority.Volumes[0]
	if next := f.etcd.nextEpoch(v.Volume); f.etcd.policy != nil && next <= v.Epoch {
		l.add(BlockEpoch, "a person: etcd is older than the authority, so nothing that it gives can be trusted", "a reservation would get epoch %d, and the authority has %d", next, v.Epoch)
	}
	r, a := f.etcd.reservation, f.etcd.activation
	if r != nil && (a == nil || a.Activation.Attempt != r.Reservation.Attempt) {
		l.add(BlockAttempt, "let that attempt go on, or give it up as its operator", "attempt %s has the volume reserved with epoch %d", r.Reservation.Attempt, r.Reservation.History.Epoch)
	}
}
