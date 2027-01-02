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
func Successor(old record.NormalAuthority, p record.TransitionPromise, configuration record.UUID, pair [2]record.Launch, fences []record.Hash) (none record.NormalAuthority, err error) {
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
	raw, err := record.EncodeNormalAuthority(next)
	if err != nil {
		return none, fmt.Errorf("%w: %w", ErrSuccessor, err)
	}
	return record.DecodeNormalAuthority(raw) // in its one form
}

// CheckSuccessor holds next against what a node knows by itself: the authority, its promise, and which two launches reported.
func CheckSuccessor(old, next record.NormalAuthority, p record.TransitionPromise, reporters [2]record.Launch) error {
	pair := [2]record.Launch{next.Sequencer, next.OwnerPartner}
	if pair != reporters && pair != [2]record.Launch{reporters[1], reporters[0]} {
		return fmt.Errorf("%w: it names other launches than those that reported", ErrSuccessor)
	}
	if len(next.Volumes) != 1 || !record.InheritsFences(next, old) {
		return fmt.Errorf("%w: other volumes, or a fence is lost", ErrSuccessor)
	}
	want, err := Successor(old, p, next.Volumes[0].Configuration, pair, next.FenceLineage)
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
