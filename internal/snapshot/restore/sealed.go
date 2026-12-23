package restore

import (
	"crypto/sha256"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/snapshot"
)

// Sealed is what CheckSealed verified.
type Sealed struct {
	SetDigest record.Hash
	Inventory snapshot.InventoryRef // the last record of the chain
}

// CheckSealed runs the part of Validate that a REPLACE needs (ab5): the seal,
// the manifest, its binding to the CUT and RELEASED records, one storage entry
// per hold-ack, and the inventory. It reads the fields Closure, Manifest,
// Seal, Signer, Inventory, CutRef, ReleasedRef, Cut, Released and Acks. The
// allowlist is bound by its digest alone: the barrier admitted hold-acks for
// exactly its entries.
func CheckSealed(in Input) (Sealed, error) {
	if err := snapshot.VerifySeal(in.Seal, in.Manifest, in.Signer); err != nil {
		return Sealed{}, refuse(ReasonSeal, "%v", err)
	}
	m, err := snapshot.DecodeRecoverySet(in.Manifest)
	if err != nil {
		return Sealed{}, refuse(ReasonManifest, "%v", err)
	}
	if err := verifyRecords(in, m); err != nil {
		return Sealed{}, err
	}
	entries := map[key]snapshot.StorageEntry{}
	for _, e := range m.Storage {
		k, err := keyOf(e.Node, e.Dataset)
		if err != nil {
			return Sealed{}, refuse(ReasonStorage, "%v", err)
		}
		entries[k] = e // the manifest codec refuses a repeated entry
	}
	if err := verifyAcks(in, entries); err != nil {
		return Sealed{}, err
	}
	if err := verifyInventory(in, m); err != nil {
		return Sealed{}, err
	}
	head, err := snapshot.VerifyInventory(in.Inventory)
	if err != nil {
		return Sealed{}, refuse(ReasonInventory, "%v", err)
	}
	return Sealed{SetDigest: sha256.Sum256(in.Manifest), Inventory: snapshot.InventoryRef{Sequence: head.Sequence, Digest: head.Digest}}, nil
}
