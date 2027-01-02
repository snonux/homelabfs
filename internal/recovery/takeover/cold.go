package takeover

// A takeover behind a cold start (task ad5, T15; docs/spec/Takeover/21-a-node-that-comes-back.md, "The cold start"): the launch of B that
// the authority names is over too, so nobody serves and nobody ever will under it. The pair is the present launches of B's node and of
// the third one. Every launch before them needs the broker's word that it ended, and the operator says so with Command.Cold.

import (
	"context"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// BlockNotCold: a cold start is named, and the B of the authority lives.
const BlockNotCold = "NOT_A_COLD_START"

// NeedsCold is the way on for a B that was started again.
const NeedsCold = "a person: that B has lost its RAM. If only its daemon was started again and its guest runs on, or if the guests of all earlier launches were stopped by the fence broker, or their host started again since, give the command with --cold: it wants a proof of each such end. Else have the broker stop the guest first, and start it again under its grant: that helps only if the launch that the old daemon ran in is still the present one of the guest, as the broker records no other. If TRANSACTION is refused beside this, do what that one says first: the volume has transactions, and what B's earlier launch knew of them has to come from the disk of the lost node"

// trigger is what the attempt is for everybody who hears of it. Etcd, both logs, each request and the manifest have it.
// a is the authority that ends.
func (c Command) trigger(a record.NormalAuthority) transition.Trigger {
	switch {
	case c.OwnerStays && c.LostNode != a.OwnerPartner.Node:
		return transition.TriggerThird
	case c.OwnerStays:
		return transition.TriggerReplace
	case c.Cold:
		return transition.TriggerCold
	}
	return transition.TriggerSequencer
}

// coldPair is launches for a cold start. B's node comes first, as in every takeover: both nodes have all frames behind S2, so a
// longer copy of the other one would only save the way of some of them.
func (l *lines) coldPair(s *seen, here, there Facts) {
	b := s.authority.OwnerPartner
	switch {
	case here.By == b || there.By == b:
		l.add(BlockNotCold, "give the command without --cold: that launch still knows what no disk does", "launch %s of node %s, the B of the authority, still runs", b.Incarnation, b.Node)
	case here.By.Node == b.Node:
		s.pair = [2]record.Launch{here.By, there.By}
	default:
		s.pair = [2]record.Launch{there.By, here.By}
	}
}

// Equivalents is SurveyConfig.Equivalents for a sequencer that gives no report, or for another node beside a sequencer that lives. A B that lives says whether it accepted a write of the
// sequencer's own clients, and no other word is taken in its place. Behind a cold start there is none, so it rests on noOwnClients: no
// build that can have run under any authority of this daemon lets a sequencer serve a client. Whoever changes that has to pass false.
// Under an authority with transactions each of them is such work, so nothing rests on that word, and kept reads what B wrote of its
// memory. It is asked under no other one: there nobody writes that.
func Equivalents(noOwnClients bool, kept func(context.Context, Survey) (survey.KeptWord, error)) func(context.Context, Survey) ([]selection.Equivalent, error) {
	return func(ctx context.Context, s Survey) ([]selection.Equivalent, error) {
		if s.OwnerStays {
			return besideOwner(s)
		}
		if on, _ := s.Authority.Runs(); on {
			return WithoutSequencer(false, kept)(ctx, s)
		}
		return WithoutSequencer(s.Cold && noOwnClients, nil)(ctx, s)
	}
}
