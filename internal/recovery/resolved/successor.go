package resolved

import (
	"bytes"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// ErrSuccessor: an authority is not the one that follows from the promise and the pair.
var ErrSuccessor = errors.New("resolved: not the successor of this attempt")

// Successor is the authority behind old (I1): everything of old, but with the epoch of the promise p, the configuration that was
// reserved with it, the two nodes that reported, and the fences by which the lost one is over: that is A, or B or the third node if A stays in its launch. The setting and the manifest version stay. Whoever
// installs it builds it by this too, as the recovery on both disks names it.
func Successor(old record.NormalAuthority, p record.TransitionPromise, configuration record.UUID, pair [2]record.Launch, fences []record.Hash) (record.NormalAuthority, error) {
	return SuccessorWith(Change{}, old, p, configuration, pair, fences)
}

// Change is what a successor changes of the nodes of the authority before it, each zero for nothing (docs/design/Fourth-node.md, slices 5 and 6).
type Change struct {
	// Admit is taken in beside the nodes of before. The successor names no launch of it, and it keeps no copy unless it is CopyTo too.
	Admit record.UUID
	// CopyTo keeps a copy from now on, in the place of the node that the successor gives up. That one stays admitted and keeps none.
	CopyTo record.UUID
}

// SuccessorWith is Successor with the change ch.
func SuccessorWith(ch Change, old record.NormalAuthority, p record.TransitionPromise, configuration record.UUID, pair [2]record.Launch, fences []record.Hash) (none record.NormalAuthority, err error) {
	hash, err := record.NormalAuthorityHash(old)
	switch {
	case err != nil:
		return none, err
	case len(old.Volumes) != 1:
		return none, fmt.Errorf("%w: a closure of %d volumes", ErrSuccessor, len(old.Volumes))
	case hash != p.PredecessorAuthority || p.RegistryRevision < old.RegistryRevision || p.Epoch <= old.Volumes[0].Epoch:
		return none, fmt.Errorf("%w: the promise is not about the authority before it", ErrSuccessor)
	case configuration == record.UUID{} || configuration == old.Volumes[0].Configuration:
		return none, fmt.Errorf("%w: no configuration of its own", ErrSuccessor)
	case pair[0] == old.Sequencer:
		if pair[1].Node == old.Sequencer.Node { // B stays too if the third node is the lost one
			return none, fmt.Errorf("%w: a sequencer that stays needs a partner", ErrSuccessor)
		}
	case pair[0].Node != old.OwnerPartner.Node || pair[1].Node == old.Sequencer.Node:
		return none, fmt.Errorf("%w: the next sequencer has to be the old partner, and then the old sequencer has no part, or the launch of the old sequencer itself", ErrSuccessor)
	}
	next := old
	next.RegistryRevision, next.Sequencer, next.OwnerPartner = p.RegistryRevision, pair[0], pair[1]
	next.Volumes = slices.Clone(old.Volumes)
	next.Volumes[0].Epoch, next.Volumes[0].Configuration = p.Epoch, configuration
	next.FenceLineage = slices.Concat(old.FenceLineage, fences)
	slices.SortFunc(next.FenceLineage, func(x, y record.Hash) int { return bytes.Compare(x[:], y[:]) })
	next.FenceLineage = slices.Compact(next.FenceLineage)
	if len(next.FenceLineage) <= len(old.FenceLineage) {
		return none, fmt.Errorf("%w: nothing new shows that the lost node is over", ErrSuccessor)
	}
	if ch.Admit != (record.UUID{}) {
		if err := MayAdmit(old, ch.Admit); err != nil {
			return none, fmt.Errorf("%w: %w", ErrSuccessor, err)
		}
		next.Admitted = sorted(append(slices.Clone(old.Admitted), ch.Admit))
	}
	if ch.CopyTo != (record.UUID{}) {
		if err := MayCopyTo(old, ch); err != nil {
			return none, fmt.Errorf("%w: %w", ErrSuccessor, err)
		}
		next.Volumes[0].Replicas = sorted([]record.UUID{pair[0].Node, pair[1].Node, ch.CopyTo})
	}
	raw, err := record.EncodeNormalAuthority(next)
	if err != nil {
		return none, fmt.Errorf("%w: %w", ErrSuccessor, err)
	}
	return record.DecodeNormalAuthority(raw) // in its one form
}

// MayAdmit is why a successor of a cannot take node in, nil if it can: a has three nodes, each with a copy of its one volume, and no transactions.
func MayAdmit(a record.NormalAuthority, node record.UUID) error {
	switch on, _ := a.Runs(); {
	case !node.Valid():
		return errors.New("no node")
	case slices.Contains(a.Admitted, node):
		return fmt.Errorf("node %s is admitted already", node)
	case len(a.Admitted) != 3 || len(a.Volumes) != 1 || !slices.Equal(a.Admitted, a.Volumes[0].Replicas):
		return fmt.Errorf("it has %d nodes, and a node is taken in beside three that each keep a copy of one volume", len(a.Admitted))
	case on:
		return errors.New("the volume has transactions, and those know three nodes only")
	}
	return nil
}

// MayCopyTo is why ch.CopyTo cannot get the copy of the node that a takeover of a gives up, nil if it can: it is the one node that is admitted, or
// taken in by the same change, and keeps none.
func MayCopyTo(a record.NormalAuthority, ch Change) error {
	on, _ := a.Runs()
	switch node := ch.CopyTo; {
	case len(a.Volumes) != 1 || len(a.Volumes[0].Replicas) != 3:
		return errors.New("a copy moves only if one volume has three")
	case slices.Contains(a.Volumes[0].Replicas, node):
		return fmt.Errorf("node %s has a copy already", node)
	case !node.Valid() || node != ch.Admit && !slices.Contains(a.Admitted, node):
		return fmt.Errorf("node %s is not admitted, and the command does not take it in", node)
	case on:
		return errors.New("the volume has transactions, and those know three nodes only")
	}
	return nil
}

func sorted(nodes []record.UUID) []record.UUID {
	slices.SortFunc(nodes, func(x, y record.UUID) int { return bytes.Compare(x[:], y[:]) })
	return nodes
}

// ChangeOf is what next changes. That one is gone, or something else is otherwise, the hash shows.
func ChangeOf(old, next record.NormalAuthority) (ch Change, err error) {
	if ch.Admit, err = added(old.Admitted, next.Admitted); err == nil {
		ch.CopyTo, err = added(old.Volumes[0].Replicas, next.Volumes[0].Replicas)
	}
	return ch, err
}

// added is the node of now that is not in before, zero for none. More than one is an error.
func added(before, now []record.UUID) (node record.UUID, err error) {
	for _, n := range now {
		switch {
		case slices.Contains(before, n):
		case node != (record.UUID{}):
			return node, fmt.Errorf("%w: it takes more than one node in, or moves more than one copy", ErrSuccessor)
		default:
			node = n
		}
	}
	return node, nil
}

// CheckSuccessor holds next against what a node knows by itself: the authority, its promise, and which two launches reported. spare is the
// node that this one knows as one that may be taken in, zero for none.
func CheckSuccessor(old, next record.NormalAuthority, p record.TransitionPromise, reporters [2]record.Launch, spare record.UUID) error {
	pair := [2]record.Launch{next.Sequencer, next.OwnerPartner}
	if pair != reporters && pair != [2]record.Launch{reporters[1], reporters[0]} {
		return fmt.Errorf("%w: it names other launches than those that reported", ErrSuccessor)
	}
	if len(old.Volumes) != 1 || len(next.Volumes) != 1 || !record.InheritsFences(next, old) {
		return fmt.Errorf("%w: other volumes, or a fence is lost", ErrSuccessor)
	}
	ch, err := ChangeOf(old, next)
	if err == nil && ch.Admit != (record.UUID{}) && ch.Admit != spare {
		err = fmt.Errorf("%w: it takes node %s in, and here none or another one has a place prepared", ErrSuccessor, ch.Admit)
	}
	if err != nil {
		return err
	}
	want, err := SuccessorWith(ch, old, p, next.Volumes[0].Configuration, pair, next.FenceLineage)
	if err != nil {
		return err
	}
	x, err := record.NormalAuthorityHash(want)
	y, also := record.NormalAuthorityHash(next)
	if err = errors.Join(err, also); err != nil {
		return fmt.Errorf("%w: %w", ErrSuccessor, err)
	}
	if x != y {
		return fmt.Errorf("%w: it changes what a takeover does not change", ErrSuccessor)
	}
	return nil
}
