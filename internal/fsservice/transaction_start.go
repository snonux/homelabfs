package fsservice

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/storage"
)

// This file is the image side of a recovery that starts at a checkpoint (r15 slice 5e;
// docs/spec/Transactions/11-start-at-a-checkpoint.md).

// StartImages are the digests that a checkpoint with a start carries of its images, by
// volume. A digest covers the whole image: its objects, names, receipts and the digest of
// each payload, whose bytes are checked against it here.
func StartImages(images []storage.Snapshot, limits storage.Limits, maxBytes int64) ([]record.MixedImage, error) {
	var out []record.MixedImage
	for _, s := range images {
		if err := storage.ValidateSnapshot(s, limits, maxBytes); err != nil {
			return nil, err
		}
		raw, err := storage.EncodeFloored(s.Image, limits)
		if err != nil {
			return nil, err
		}
		out = append(out, record.MixedImage{Volume: s.Image.Volume, SHA256: sha256.Sum256(raw)})
	}
	slices.SortFunc(out, func(a, b record.MixedImage) int { return slices.Compare(a.Volume[:], b.Volume[:]) })
	return out, nil
}

// TransactionPrefix is the history up to a finished slot of an authority that still runs, with
// the images there (part 12 of the transactions, item 9). It starts no service.
type TransactionPrefix struct {
	in        TransactionRecovery
	place     record.SelectedRef
	recovered *origintxn.Recovered
	images    []storage.Snapshot
}

// RecoverTransactionPrefix is RecoverTransactions for the authority in.Evidence.Successor, which
// still runs, up to p, see origintxn.RecoverPrefix. in.Images are those that the evidence begins
// at. The images it makes are at that authority's epoch, and so are the receipts of the operations
// above those images. Whoever replays the same prefix from the same start gets the same bytes.
// They are not the running view's: its receipts bind the operations as A published them. It
// decides nothing and keeps nothing, and it proves no other checkpoint.
func RecoverTransactionPrefix(ctx context.Context, in TransactionRecovery, p origintxn.Prefix) (*TransactionPrefix, error) {
	if in.Offered != nil || in.Captured != nil || in.Retain != nil || in.Accept != nil {
		return nil, fmt.Errorf("%w: a prefix proves no images and keeps no evidence", fsapi.Invalid)
	}
	recovered, err := origintxn.RecoverPrefix(in.Evidence, p)
	if err != nil {
		return nil, recoveryError(err)
	}
	h, err := historyBase(ctx, in, recovered)
	if err != nil {
		return nil, err
	}
	if err := h.replayEffects(ctx, in, recovered.Effects(), successorReplay); err != nil {
		return nil, err
	}
	return &TransactionPrefix{in: in, place: p.Cut, recovered: recovered, images: h.images}, nil
}

// Images are those at the prefix's place. The caller must not change them.
func (p *TransactionPrefix) Images() []storage.Snapshot { return slices.Clone(p.images) }

// StartFacts are what a checkpoint at the prefix's place says, so that a recovery can begin
// there, with the digests of the images.
func (p *TransactionPrefix) StartFacts() (record.MixedChain, error) {
	images, err := StartImages(p.images, p.in.Limits, p.in.MaxBytes)
	if err != nil {
		return record.MixedChain{}, err
	}
	m, err := p.recovered.StartFacts(p.place, images)
	return m, recoveryError(err)
}

// StartInside is the start that the checkpoint cp makes together with Images, if cp says what
// the prefix found and names these images. It is the only proof that both get: keep the images
// and cp durably, and then the start's digest.
func (p *TransactionPrefix) StartInside(cp record.MixedClosureCheckpoint) (*origintxn.Start, error) {
	s, err := p.recovered.StartInside(cp)
	if err != nil {
		return nil, recoveryError(err)
	}
	if err := sameImages(p.in, p.images, cp.Mixed.Start.Images); err != nil {
		return nil, err
	}
	return s, nil
}

// startImages refuses other images than those of the start.
func startImages(in TransactionRecovery) error {
	if in.Evidence.Start == nil {
		return nil
	}
	return sameImages(in, in.Images, in.Evidence.Start.Checkpoint.Mixed.Start.Images)
}

// provable refuses the proof of a checkpoint with a start without the images that it names:
// they are the base of a later recovery, and only this comparison with the replay proves
// them.
func provable(in TransactionRecovery) error {
	if in.Evidence.Checkpoint == nil || in.Evidence.Checkpoint.Mixed.Start == nil {
		return nil
	}
	if in.Captured != nil || len(in.Offered) == 0 {
		return fmt.Errorf("%w: a checkpoint with a start needs its offered images", fsapi.Unsupported)
	}
	return sameImages(in, in.Offered, in.Evidence.Checkpoint.Mixed.Start.Images)
}

func sameImages(in TransactionRecovery, images []storage.Snapshot, want []record.MixedImage) error {
	got, err := StartImages(images, in.Limits, in.MaxBytes)
	if err != nil {
		return err
	}
	if !slices.Equal(got, want) {
		return fmt.Errorf("%w: these are not the images of the checkpoint", fsapi.Stale)
	}
	return nil
}
