package fsservice

import (
	"context"
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/verify"
	"git.buetow.org/homelabfs/internal/storage"
)

// The replay of an authority from its first slot, for a node that has no
// checkpoint. It has the checks of ReplicaSuffix and CheckReplicaPublications.
// What the cut of a checkpoint proves there is proven here by slot 1: it has
// no slot before it, and each grant names the baseline.

// PublishedCut finds the cut of slot in the chain of certificates that ends
// at told, a cut that A itself said is published. A publishes in the order of
// the slots, so every slot before told is published too, and each certificate
// names the exact one before it. A certificate that merely lies in a copied
// journal cannot get in.
func PublishedCut(ctx context.Context, told record.SelectedRef, slot uint64, h ReplicaHistory) (record.SelectedRef, error) {
	if h == nil || slot == 0 || slot > told.Slot.Serial {
		return record.SelectedRef{}, fsapi.Invalid
	}
	at := told
	for at.Slot.Serial > slot {
		if err := ctx.Err(); err != nil {
			return record.SelectedRef{}, err
		}
		s, err := slotAt(at, h)
		if err != nil {
			return record.SelectedRef{}, err
		}
		at = *s.selection.Predecessor
	}
	return at, nil
}

// GenesisSuffix is ReplicaSuffix for all publications from slot 1 through the
// cut through. It decides nothing: CheckGenesisPublications does. It only
// refuses a foreign baseline first, on which no write could be repeated.
func GenesisSuffix(baseline record.Hash, through record.SelectedRef, limit int, h ReplicaHistory) (logicalview.PublishedSuffix, error) {
	var none logicalview.PublishedSuffix
	if h == nil || limit < 0 || through.Slot.Serial == 0 {
		return none, fsapi.Invalid
	}
	if through.Slot.Serial > uint64(limit) {
		return none, logicalview.ErrFull
	}
	var chain []publishedSlot // newest first
	at := through
	for at.Slot.Serial > 1 {
		s, err := slotAt(at, h)
		if err != nil {
			return none, err
		}
		chain = append(chain, s)
		at = *s.selection.Predecessor
	}
	first, err := certificateAt(at, h)
	if err != nil {
		return none, err
	}
	if first.selection.Predecessor != nil {
		return none, fmt.Errorf("%w: the certificate of slot 1 names a slot before it", fsapi.Stale)
	}
	if err := namesBaseline(first.selection.Grant, baseline, h); err != nil {
		return none, err
	}
	return suffixOf(append(chain, first), through, h), nil
}

// CheckGenesisPublications is CheckReplicaPublications for the replay of all
// slots of a from the first one on. baseline is the hash of what the replay
// starts from; a grant that names another one is refused.
func CheckGenesisPublications(a record.NormalAuthority, baseline record.Hash, frames verify.Frames) (logicalview.CheckPublication, error) {
	if frames == nil || baseline == (record.Hash{}) {
		return nil, fsapi.Invalid
	}
	check, err := checkPublications(a, nil, frames, genesisPositions(a))
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, before storage.Image, c logicalview.Claim) error {
		if err := check(ctx, before, c); err != nil {
			return err
		}
		// The checks above bound the certificate and its grant to c.
		_, p, err := heldPayload[record.SlotSelection](frames, c.Evidence.Selected.Certificate)
		if err != nil {
			return err
		}
		return namesBaseline(p.Grant, baseline, frames)
	}, nil
}

func namesBaseline(grant record.NormalRef, baseline record.Hash, frames verify.Frames) error {
	_, g, err := heldPayload[record.NormalGrant](frames, grant)
	if err != nil {
		return err
	}
	if g.Baseline != baseline {
		return fmt.Errorf("%w: the grant of slot %d is for another baseline", fsapi.Stale, g.Slot.Serial)
	}
	return nil
}
