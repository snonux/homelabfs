package fsservice

import (
	"crypto/sha256"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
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
		raw, err := storage.EncodeImage(s.Image, limits)
		if err != nil {
			return nil, err
		}
		out = append(out, record.MixedImage{Volume: s.Image.Volume, SHA256: sha256.Sum256(raw)})
	}
	slices.SortFunc(out, func(a, b record.MixedImage) int { return slices.Compare(a.Volume[:], b.Volume[:]) })
	return out, nil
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
