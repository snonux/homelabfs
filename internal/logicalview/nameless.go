package logicalview

import (
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/storage"
)

// Objects that end with their last name (task tg5; docs/design/Core-client-receipts.md, "The
// space of an object without a name"). The projection does it (internal/storage/nameless.go).
// Every replay must do the same at the same slot: with the other setting it would refuse an
// acknowledged write, or go on with other files. So the setting is a part of the state, and
// nothing changes it.

// ErrNamelessEnd is the refusal of a state or of files that were made with the other setting
// of Config.NamelessEnd.
var ErrNamelessEnd = fmt.Errorf("%w: made with the other setting of nameless end", fsapi.Unsupported)

var (
	errNamelessLedger = fmt.Errorf("%w: nameless end needs a permanent ledger, which keeps the IDs of the ended objects", fsapi.Unsupported)
	// The recovery of a transaction replays its commits outside the view, and does it as the authority says.
	errNamelessTransactions = fmt.Errorf("%w: a view with nameless end takes no transactions under an authority that does not say both", fsapi.Unsupported)
	errObjectName           = fmt.Errorf("%w: a new object has not the ID of its operation, as this authority wants it", fsapi.Stale)
)

// namesObjects is whether each new object has the ID of the operation that makes it: with transactions beside nameless end
// (docs/spec/Transactions/22-removed-files.md). Then the operations alone keep the ID of an ended object from coming again.
func (c Config) namesObjects() bool { return c.NamelessEnd && c.Authority.NamesObjects() }

// NamesObjects is record.NormalAuthority.NamesObjects of the view's authority, if the view does so.
func (s *Store) NamesObjects() bool { return s.config.namesObjects() }

// CheckObjectNames holds the objects that op makes to that rule.
func CheckObjectNames(op storage.Operation) error {
	for _, c := range op.Objects {
		if c.Before == 0 && c.After.Attr.Object.Allocation != op.ID {
			return errObjectName
		}
	}
	return nil
}

func (c Config) checkNamelessEnd() error {
	if c.NamelessEnd && c.Limits.Ledger == 0 {
		return errNamelessLedger
	}
	return nil
}

// marked returns files with the setting of the view. They may have the mark only if the
// view has it too.
func (c Config) marked(files storage.Snapshot) (storage.Snapshot, error) {
	if files.Image.NamelessEnd && !c.NamelessEnd {
		return files, ErrNamelessEnd
	}
	files.Image.NamelessEnd = c.NamelessEnd
	return files, nil
}
