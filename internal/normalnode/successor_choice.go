package normalnode

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Why a start has no authority to use. No authority is installed then, and none of them ever
// means "take the old one". The first four can pass by themselves, so the caller looks again:
// a mixed vector too, for an I4 may lie between two reads. ErrActivationRoles, ErrSuccessorFile,
// ErrNotSuccessor (which G-06 calls QUARANTINED), ErrActivationFile and ErrActivationLost need a person.
var (
	// ErrNoActivation: etcd answered, and it names no authority for this closure.
	ErrNoActivation = errors.New("normalnode: etcd has no activation for the installed authority's volumes")
	// ErrActivationUnread: etcd did not answer, refused the read, or holds what is no
	// activation. The cause is wrapped (coord.ErrUnavailable, coord.ErrDenied).
	ErrActivationUnread = errors.New("normalnode: the activation cannot be read")
	// ErrActivationMixed: the volumes' activations are not of one transaction.
	ErrActivationMixed = errors.New("normalnode: the volumes have activations that do not belong together")
	// ErrSuccessorAbsent: etcd names an authority that is not on this disk.
	ErrSuccessorAbsent = errors.New("normalnode: etcd activated an authority that is not on this node's disk")
	// ErrActivationRoles: etcd names this authority with another sequencer or partner.
	ErrActivationRoles = errors.New("normalnode: the activation and its authority name different launches")
)

// AuthorityChoice is the authority that a start may go on with. It is no right: the
// promise floor and every other check of an install still decide.
type AuthorityChoice struct {
	Authority record.NormalAuthority
	Hash      record.Hash
	Successor bool // a stored successor, not the installed file
}

// Choose says which of the authorities on this disk a start goes on with: exactly the one
// that etcd's activation names. That is a function of the installed file, the stored
// successors and etcd's answer; it writes nothing. Without an answer that names one of them
// there is an error and no choice. In particular the installed authority is not taken then:
// etcd may have activated its successor long ago.
//
// Only the file that etcd names is read, and those of its predecessors. A damaged one that
// nobody names is a leftover of an attempt that never was activated, and holds nothing.
func (s *SuccessorFiles) Choose(ctx context.Context, etcd ActivationReader) (AuthorityChoice, error) {
	var none AuthorityChoice
	old, oldHash, err := s.installed()
	if err != nil {
		return none, err
	}
	x, err := closureActivation(ctx, etcd, old)
	if err != nil {
		return none, err
	}
	if err := s.stillActive(x); err != nil {
		return none, err
	}
	c := AuthorityChoice{Authority: old, Hash: oldHash}
	if x.Authority != hex.EncodeToString(oldHash[:]) {
		if c, err = s.chooseSuccessor(old, oldHash, x); err != nil {
			return none, err
		}
	}
	if record.Launch(x.Sequencer) != c.Authority.Sequencer || record.Launch(x.Partner) != c.Authority.OwnerPartner {
		return none, fmt.Errorf("%w: %x", ErrActivationRoles, c.Hash[:6])
	}
	return c, nil
}

// chooseSuccessor takes the stored successor that x names. Its file may have come here by
// other hands than Store's, so it is checked as if it were new.
func (s *SuccessorFiles) chooseSuccessor(old record.NormalAuthority, oldHash record.Hash, x coord.Activation) (AuthorityChoice, error) {
	var none AuthorityChoice
	hashes := make([]record.Hash, 1+len(x.Lineage))
	for i, text := range append([]string{x.Authority}, x.Lineage...) {
		if n, err := hex.Decode(hashes[i][:], []byte(text)); err != nil || n != len(hashes[i]) {
			return none, fmt.Errorf("%w: no hash: %q", ErrActivationUnread, text)
		}
	}
	next, ok, err := s.load(hashes[0])
	if err != nil {
		return none, err
	}
	if !ok {
		return none, fmt.Errorf("%w: %s", ErrSuccessorAbsent, x.Authority)
	}
	if err := s.descends(old, oldHash, next, hashes[1:]); err != nil {
		return none, err
	}
	return AuthorityChoice{Authority: next, Hash: hashes[0], Successor: true}, nil
}

// closureActivation reads the activation of each volume of a and returns the one vector
// that they form. All are read before anything is concluded: a volume without one beside a
// volume with one is no "not yet activated".
func closureActivation(ctx context.Context, etcd ActivationReader, a record.NormalAuthority) (coord.Activation, error) {
	var none coord.Activation
	if etcd == nil {
		return none, fmt.Errorf("%w: %w", ErrActivationUnread, coord.ErrUnavailable)
	}
	if len(a.Volumes) == 0 || len(a.Volumes) > coord.MaxClosureMembers {
		return none, coord.ErrClosureTooLarge
	}
	var found []coord.ActivationRecord
	for _, v := range a.Volumes {
		got, err := etcd.GetActivation(ctx, v.Volume)
		if ctx.Err() != nil {
			return none, fmt.Errorf("%w: %w", ErrActivationUnread, ctx.Err())
		}
		if errors.Is(err, coord.ErrNotFound) {
			continue
		}
		if err != nil {
			return none, fmt.Errorf("%w: volume %v: %w", ErrActivationUnread, v.Volume, err)
		}
		if got.Revision <= 0 || !got.Activation.ValidFor(a.Cluster, v.Volume) {
			return none, fmt.Errorf("%w: volume %v: no valid activation", ErrActivationUnread, v.Volume)
		}
		found = append(found, got)
	}
	switch {
	case len(found) == 0:
		return none, ErrNoActivation
	case len(found) != len(a.Volumes):
		return none, fmt.Errorf("%w: %d of %d volumes have one", ErrActivationMixed, len(found), len(a.Volumes))
	}
	for _, x := range found[1:] {
		if !sameVector(found[0], x) {
			return none, fmt.Errorf("%w: volume %v", ErrActivationMixed, x.Activation.Volume)
		}
	}
	return found[0].Activation, nil
}

// descends refuses next unless it follows the installed authority old and every one of its
// predecessors that this disk has, of which there must be at least one (G-06: the current
// authority takes the place of the local one only if it descends from it). A stored
// predecessor was itself checked when it was stored, so the chain goes back to old. A
// predecessor that is damaged refuses too: it is no leftover, for the attempt names it, and
// without it the descent cannot be shown.
func (s *SuccessorFiles) descends(old record.NormalAuthority, oldHash record.Hash, next record.NormalAuthority, predecessors []record.Hash) error {
	if err := s.follows(old, next); err != nil {
		return err
	}
	known := false
	for _, hash := range predecessors {
		if hash == oldHash {
			known = true
			continue
		}
		p, ok, err := s.load(hash)
		if err != nil {
			return err
		}
		if !ok {
			continue // of another volume of the closure, or unknown here
		}
		if err := s.follows(p, next); err != nil {
			return err
		}
		known = true
	}
	if !known {
		return fmt.Errorf("%w: this disk has none of its %d predecessors", ErrNotSuccessor, len(predecessors))
	}
	return nil
}

// follows compares what two authorities can show: one cluster, registry, recovery
// generation and closure, no older registry revision or manifest version, every fence of the
// one before, the same volumes, each of the same generation and in a later epoch, and this node
// admitted. A loss record, which starts another recovery generation, has its own way. Whether a
// takeover must raise the manifest version is open in the specs, so an equal one is let through.
func (s *SuccessorFiles) follows(old, next record.NormalAuthority) error {
	refuse := func(why string) error { return fmt.Errorf("%w: %s", ErrNotSuccessor, why) }
	switch {
	case next.Cluster != old.Cluster || next.Registry != old.Registry || next.Closure != old.Closure:
		return refuse("another cluster, registry or closure")
	case next.RecoveryGeneration != old.RecoveryGeneration:
		return refuse("another recovery generation")
	case next.RegistryRevision < old.RegistryRevision || next.ManifestVersion < old.ManifestVersion:
		return refuse("an older registry revision or manifest version")
	case !record.InheritsFences(next, old):
		return refuse("it lost a fence of the one before")
	case !record.KeepsSettings(next, old):
		return refuse("another setting of all_origin_nameless_end, or none any more")
	case !slices.Contains(next.Admitted, s.local):
		return refuse("this node is not admitted")
	case len(next.Volumes) != len(old.Volumes):
		return refuse("other volumes")
	}
	for i, v := range old.Volumes { // both are sorted by the encoding's rule
		n := next.Volumes[i]
		if n.Volume != v.Volume || n.Generation != v.Generation {
			return refuse("other volumes")
		}
		if n.Epoch <= v.Epoch {
			return refuse(fmt.Sprintf("volume %v is in epoch %d, not above %d", v.Volume, n.Epoch, v.Epoch))
		}
	}
	return nil
}
