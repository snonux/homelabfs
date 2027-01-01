package nextview

// The view that a rollback begins with for a volume with transactions (docs/spec/Transactions/24-a-set-with-transactions.md): the files of
// a start inside an authority, which every node had at the cut of the set.

import (
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/storage"
)

// RestoredStart is Restored for the start k of old, whose one image is files. At a start no transaction is open, so the files are all of it.
//
// The IDs of the operations before it are not kept, nor what each was told: the sequence of the files begins again at zero, without a receipt.
// An ID is of one launch, and no launch from before the rollback can ask anything any more. Who asks for the answer of a call from before
// hears that the volume went back (RolledBack).
//
// That k is the start of the set is for the caller to prove (restore.Validate), and that files is its image too (keepstore.ReadStart).
func RestoredStart(old record.NormalAuthority, k record.MixedClosureCheckpoint, files storage.Snapshot) (*View, error) {
	hash, err := record.NormalAuthorityHash(old)
	if err != nil {
		return nil, err
	}
	m, p := k.Manifest, files.Image.Position
	runs, _ := old.Runs()
	ends, stated := old.NamelessEnd()
	switch {
	case !runs || k.Mixed.Inside == nil || k.Mixed.Start == nil || len(k.Mixed.Open) > 0:
		return nil, fmt.Errorf("nextview: %w: no start inside an authority with transactions, or one with an open one", fsapi.Stale)
	case len(old.Volumes) != 1 || len(m.Volumes) != 1 || m.Cluster != old.Cluster || m.Closure != old.Closure || m.Volumes[0].Volume != old.Volumes[0].Volume ||
		m.Volumes[0].Generation != old.Volumes[0].Generation || p.Volume != old.Volumes[0].Volume || p.Generation != old.Volumes[0].Generation || p.Epoch != old.Volumes[0].Epoch:
		return nil, fmt.Errorf("nextview: %w: the start is of another volume", fsapi.Stale)
	case m.Authority != hash || m.Cut.Slot.Authority != hash || m.Cut.Slot.Sequencer != old.Sequencer || m.Volumes[0].Cut != m.Cut:
		return nil, fmt.Errorf("nextview: %w: a start of another authority", fsapi.Stale)
	case stated && ends != files.Image.NamelessEnd:
		return nil, fmt.Errorf("nextview: %w: the files say %t of all_origin_nameless_end, and their authority %t", fsapi.Stale, files.Image.NamelessEnd, ends)
	}
	image := files.Image
	image.Position.Sequence, image.ReceiptFloor, image.Receipts = 0, 0, nil
	v := &View{old: old, through: m.Cut.Slot.Serial, cut: &m.Cut, answers: map[record.UUID]Answer{}, rolledBack: true}
	v.inherited.Files, v.inherited.NamelessEnd = storage.Snapshot{Image: image, Data: files.Data}, image.NamelessEnd
	v.last = Answer{Slot: v.through, Grant: m.Cut.Certificate} // no slot of its own is told any more, and the certificate names it as well
	v.history, err = v.sum(hash)
	return v, err
}
