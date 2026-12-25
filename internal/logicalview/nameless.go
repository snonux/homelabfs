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
	// The recovery of a transaction replays its commits outside the view.
	errNamelessTransactions = fmt.Errorf("%w: a view with nameless end takes no transactions", fsapi.Unsupported)
)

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
