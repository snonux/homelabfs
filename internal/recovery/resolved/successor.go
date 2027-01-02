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
	return SuccessorWith(record.UUID{}, old, p, configuration, pair, fences)
}

// SuccessorWith is Successor, and takes the node admit in beside those of old, zero for none (docs/design/Fourth-node.md, slice 5). That node
// keeps no copy, and the successor names no launch of it.
func SuccessorWith(admit record.UUID, old record.NormalAuthority, p record.TransitionPromise, configuration record.UUID, pair [2]record.Launch, fences []record.Hash) (none record.NormalAuthority, err error) {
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
	if admit != (record.UUID{}) {
		if err := MayAdmit(old, admit); err != nil {
			return none, fmt.Errorf("%w: %w", ErrSuccessor, err)
		}
		next.Admitted = append(slices.Clone(old.Admitted), admit)
		slices.SortFunc(next.Admitted, func(x, y record.UUID) int { return bytes.Compare(x[:], y[:]) })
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

// Admits is the node that next has and old has not, zero for none. More than one is an error.
func Admits(old, next record.NormalAuthority) (node record.UUID, err error) {
	for _, n := range next.Admitted {
		switch {
		case slices.Contains(old.Admitted, n):
		case node != (record.UUID{}):
			return node, fmt.Errorf("%w: it takes more than one node in", ErrSuccessor)
		default:
			node = n
		}
	}
	return node, nil // one that is gone is seen by the hash
}

// CheckSuccessor holds next against what a node knows by itself: the authority, its promise, and which two launches reported. spare is the
// node that this one knows as one that may be taken in, zero for none.
func CheckSuccessor(old, next record.NormalAuthority, p record.TransitionPromise, reporters [2]record.Launch, spare record.UUID) error {
	pair := [2]record.Launch{next.Sequencer, next.OwnerPartner}
	if pair != reporters && pair != [2]record.Launch{reporters[1], reporters[0]} {
		return fmt.Errorf("%w: it names other launches than those that reported", ErrSuccessor)
	}
	if len(next.Volumes) != 1 || !record.InheritsFences(next, old) {
		return fmt.Errorf("%w: other volumes, or a fence is lost", ErrSuccessor)
	}
	admit, err := Admits(old, next)
	if err == nil && admit != (record.UUID{}) && admit != spare {
		err = fmt.Errorf("%w: it takes node %s in, and here none or another one has a place prepared", ErrSuccessor, admit)
	}
	if err != nil {
		return err
	}
	want, err := SuccessorWith(admit, old, p, next.Volumes[0].Configuration, pair, next.FenceLineage)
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
