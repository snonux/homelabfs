package normalnode

// The authority of a rollback with transactions (or3; docs/spec/Transactions/24-a-set-with-transactions.md). It is a first authority in all but its
// files: no transaction of the set is open, and who asks for one from before hears that the volume went back. So every recovery, proof and start
// behind it takes the files of the set where that of a first authority takes the empty volume.

import (
	"context"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/storage"
)

// beginsLineage says whether nothing of a transaction came before a: the first authority of its volumes, or one of a rollback. The store of takeovers
// has nothing of it, and every node finds what it began with in another way.
func beginsLineage(a record.NormalAuthority) bool {
	on, _ := a.Runs()
	return record.FirstAuthority(a) || on && record.RestoredAuthority(a)
}

// restoredFiles are the files that the restored authority a begins with, in its epoch, and their name.
func (s *roleState) restoredFiles(ctx context.Context, a record.NormalAuthority) (files storage.Snapshot, limits storage.Limits, hash record.Hash, err error) {
	limits = s.cfg.Limits.WithDefaults().Storage
	of, err := record.NormalAuthorityHash(a)
	if err != nil {
		return files, limits, hash, err
	}
	base := s.succeeds(of).base()
	if base == nil && s.restoredBase != nil {
		if base, err = s.restoredBase(of); err != nil {
			return files, limits, hash, err
		}
	}
	if base == nil { // never the empty volume in its place
		return files, limits, hash, fmt.Errorf("%w: the authority %x came of a rollback, and the files of that are not beside the authority file", ErrNoBase, of[:6])
	}
	if files, err = base.Inherited().Baseline(ctx, logicalview.Config{Authority: a, Limits: s.cfg.Limits}); err == nil {
		hash, err = baselineHash(files, limits)
	}
	return files, limits, hash, err
}
