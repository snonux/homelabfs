package normalnode

// A damaged newest checkpoint is made whole again (task 9d5, slice 6c5c;
// docs/design/Core-client-retirement.md, "When the view is full"). Any newer slot would
// replace it, but a full view makes none. So the producer makes the same files once more
// and the store puts them under their names (closurestore/heal.go). Only with the key
// all_origin_retirement: without it nothing is ever written over.
//
// It is for the newest checkpoint alone. A claim artifact of an earlier one is not made
// again; the error names it.

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
)

var (
	errOtherBytes = errors.New("normalnode: made again it has another name, so nothing is replaced")
	errNoList     = errors.New("normalnode: this lifetime never read the list of its claim artifacts")
)

// claimList names the claim artifacts of the checkpoint of, with its cut: the first claim
// after them must follow it. Only the baseline has the list on the disk. Its memory, a
// Range for 16 slots or more, is counted in answerBytes (listBytes for a slot).
type claimList struct {
	of     record.Hash
	cut    record.SelectedRef
	ranges []baseline.Range
}

const listBytes = 16

// openStore opens the store of a. With the key it heals, and what the last store of this
// lifetime knew is put right if the disk shows something else.
func (p *checkpointer) openStore(ctx context.Context, a record.NormalAuthority) (*closurestore.Store, error) {
	if !p.ranged() {
		return closurestore.Open(ctx, p.o.Backend, a.Cluster, a.Closure)
	}
	return closurestore.OpenHealing(ctx, p.o.Backend, a.Cluster, a.Closure, p.known, func(damage error) {
		p.telling.Lock()
		defer p.telling.Unlock()
		p.tell(damage)
	})
}

// heal makes the current checkpoint whole, which could not be read back because of damage,
// and proves it. Both manifests come from memory, the files from the view if no newer slot
// is published. nil means that it is proven now.
func (p *checkpointer) heal(ctx context.Context, a record.NormalAuthority, cl *closure, store *closurestore.Store, damage error) error {
	if !p.ranged() || !damaged(damage) {
		return damage // a disk that does not answer is not a damaged file
	}
	if err := store.Mend(ctx); err != nil {
		return fmt.Errorf("%w; not healed: %w", damage, err)
	}
	damage = p.prove(ctx, a, store)
	if damage == nil || !damaged(damage) {
		return damage
	}
	current, _, err := store.Current()
	if err != nil {
		return err
	}
	if k, _ := cl.published.Newest(); k != current.Manifest.Cut {
		return damage // the next checkpoint replaces it
	}
	if err := p.again(ctx, a, cl, store, current); err != nil {
		return fmt.Errorf("%w; not healed: %w", damage, err)
	}
	return p.prove(ctx, a, store)
}

// damaged reports whether err is of a file that may be written again: it has other bytes, or
// the disk could not give them in several passes.
func damaged(err error) bool {
	return errors.Is(err, closurestore.ErrCorrupt) || errors.Is(err, closurestore.ErrUnreadable)
}

// again makes the newest claim artifact and the baseline of current from the view and
// stores them. What is whole on the disk stays untouched.
func (p *checkpointer) again(ctx context.Context, a record.NormalAuthority, cl *closure, store *closurestore.Store, current closurestore.Checkpoint) error {
	if p.list.of != current.Digest {
		return errNoList
	}
	cut, err := p.awaitCut(ctx, a, cl)
	if err != nil {
		return err
	}
	if cut.Cut != current.Manifest.Cut {
		return nil // a slot came meanwhile: the next checkpoint replaces this one
	}
	if err := p.claimsAgain(ctx, a, store, cut); err != nil {
		return err
	}
	b, err := baseline.New(a, cut.state)
	if err != nil {
		return err
	}
	if b, err = b.WithRanges(p.list.ranges); err != nil {
		return err
	}
	raw, _, err := b.Encode()
	if err != nil {
		return err
	}
	return putAgain(ctx, store, raw, current.Manifest.Baseline)
}

// claimsAgain stores the newest claim artifact. If the view gave one of its claims up,
// nobody can make it: then it is left alone, and the proof says whether it is damaged.
func (p *checkpointer) claimsAgain(ctx context.Context, a record.NormalAuthority, store *closurestore.Store, cut clientCut) error {
	last := p.list.ranges[len(p.list.ranges)-1]
	claims, err := claimsUpTo(cut.state.Claims, cut.Cut)
	if err != nil {
		return err
	}
	if everySlot(claims, last.First, cut.Cut) != nil {
		return nil
	}
	var fresh []logicalview.Claim
	for serial := last.First; serial <= last.Last; serial++ {
		fresh = append(fresh, claims[serial])
	}
	raw, _, err := baseline.EncodeClaims(a.Cluster, a.Closure, fresh)
	if err != nil {
		return err
	}
	if err := putAgain(ctx, store, raw, last.Artifact); err != nil {
		return err
	}
	p.decoded.Written(last.Artifact)
	return nil
}

// putAgain stores raw if it is exactly the artifact ref. Other bytes would only be one more
// file that nobody names.
func putAgain(ctx context.Context, store *closurestore.Store, raw []byte, ref record.ArtifactRef) error {
	if closurestore.Reference(raw) != ref {
		return fmt.Errorf("artifact %s: %w", ref.Name, errOtherBytes)
	}
	_, err := store.Put(ctx, raw)
	return err
}

// remembered sets b to the claims of the checkpoint d as this lifetime remembers their list,
// if all of its artifacts are whole. ids is the view's ledger.
func (p *checkpointer) remembered(ctx context.Context, e *checkpointEvidence, d record.Hash, ids []logicalview.RecoveryIdentity, b *baseline.Baseline) bool {
	if p.list.of != d {
		return false
	}
	listed := baseline.Listed(e.a.Cluster, e.a.Closure, p.list.cut, p.list.ranges, ids)
	if listed.ClaimsFrom(e.store.Get).CheckClaims(ctx, &p.decoded) != nil {
		return false
	}
	*b = listed
	return true
}
