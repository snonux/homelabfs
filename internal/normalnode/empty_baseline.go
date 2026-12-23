package normalnode

import (
	"context"
	"crypto/rand"
	"fmt"
	"sync"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// AuthorityCommitted is a Committed that captures its baseline for the
// authority being installed. A's install calls BaselineFor in place of
// Baseline when the configured Committed implements it.
type AuthorityCommitted interface {
	Committed
	BaselineFor(ctx context.Context, a record.NormalAuthority) (storage.Snapshot, storage.Limits, error)
}

// EmptyBaseline is the committed state of the daemon serve path (task 435):
// on each install it formats a fresh, empty store for the authority's one
// volume in RAM (a private root directory of mode 0755 owned by UID 0, at
// the volume's generation, configuration and epoch, sequence 0) and
// captures it as the verified baseline. Owner default (standing rule,
// smallest scope): daemoncli has no normal volume store, and restoring an
// existing normal3 history is RC21/W1 work, so A's closure starts empty and
// nothing of the local disposable volume is read or exported. The store
// lives only for the capture: storage.Store and vfs.Simulator hold no OS
// resource and have no Close, so the store and its two RAM filesystems are
// dropped (unreferenced) once BaselineFor returns.
type EmptyBaseline struct {
	Limits   storage.Limits
	MaxBytes int64
	// Shared derives the IDs of the root directory from the authority instead
	// of drawing them, so that every node knows the root (Client.Root, 9d5).
	Shared bool
}

// Baseline refuses: the empty baseline needs the authority's volume.
func (EmptyBaseline) Baseline(context.Context) (storage.Snapshot, storage.Limits, error) {
	return storage.Snapshot{}, storage.Limits{}, fmt.Errorf("normalnode: the empty baseline needs the installed authority")
}

// BaselineFor formats and captures the empty volume of a.
func (b EmptyBaseline) BaselineFor(ctx context.Context, a record.NormalAuthority) (storage.Snapshot, storage.Limits, error) {
	if len(a.Volumes) != 1 {
		return storage.Snapshot{}, storage.Limits{}, fmt.Errorf("normalnode: one closure volume per authority: %w", fsapi.Unsupported)
	}
	v := a.Volumes[0]
	ids, err := b.rootIDs(a)
	if err != nil {
		return storage.Snapshot{}, storage.Limits{}, err
	}
	root := fsapi.ObjectID{Home: v.Volume, Allocation: ids[0]}
	object := storage.Object{Descriptor: storage.Descriptor{Object: root, Kind: fsapi.Directory, Creation: ids[1]},
		Attr: fsapi.Attr{Object: root, Kind: fsapi.Directory, Mode: 0o755, Nlink: 2, Revision: 1}, LedgerRevision: 1, Parent: &storage.Parent{Object: root, Revision: 1}}
	data, err := vfs.NewSimulator(vfs.Config{})
	var journal *vfs.Simulator
	if err == nil {
		journal, err = vfs.NewSimulator(vfs.Config{})
	}
	var s *storage.Store
	if err == nil {
		position := fsapi.Position{Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch}
		s, err = storage.Format(ctx, data, journal, storage.Config{Volume: v.Volume, Root: root, Limits: b.Limits}, object, position)
	}
	if err != nil {
		return storage.Snapshot{}, storage.Limits{}, fmt.Errorf("normalnode: empty baseline: %w", err)
	}
	return StoreBaseline{Store: s, Exclusive: new(sync.Mutex), Limits: b.Limits, MaxBytes: b.MaxBytes}.Baseline(ctx)
}

// rootIDs returns the allocation and the creation ID of the root directory.
func (b EmptyBaseline) rootIDs(a record.NormalAuthority) (ids [2]fsapi.UUID, err error) {
	if b.Shared {
		hash, err := record.NormalAuthorityHash(a)
		return [2]fsapi.UUID{authorityID(hash, "ROOT"), authorityID(hash, "ROOT-CREATION")}, err
	}
	for i := range ids {
		if _, err := rand.Read(ids[i][:]); err != nil {
			return ids, err
		}
	}
	return ids, nil
}
