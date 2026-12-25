package storage

import (
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Objects that end with their last name (task tg5; docs/design/Core-client-receipts.md, "The
// space of an object without a name"). In an image with NamelessEnd the operation that takes
// the last name of an object takes the object with its bytes, and a removed name leaves no
// tombstone. This follows from the operation alone, so every replay does it at the same
// place. The image then no longer knows the ID of the object: whoever projects on it must
// hold a new object to a permanent ledger first, as with a receipt floor (floored.go).

// errNamelessEnd is the refusal of a local store, whose objects live until a Reclaim, and of
// a catalog written without the mark.
var errNamelessEnd = fmt.Errorf("%w: an image whose objects end with their last name is only for a view that was begun so", fsapi.Unsupported)

// endNameless takes out of a checked overlay what op left without a name.
func endNameless(ov *overlay, op Operation) error {
	if len(op.Pins) > 0 || op.Kind == Reclaim {
		return errNamelessEnd // nobody has anything here that outlives a name
	}
	for id, o := range ov.objects {
		if o.Attr.Nlink == 0 {
			delete(ov.objects, id)
			ov.gone[id] = true
		}
	}
	for k, e := range ov.entries {
		if e.Target == nil {
			delete(ov.entries, k)
			ov.unnamed = append(ov.unnamed, k)
		}
	}
	return nil
}

// checkNamelessEnd refuses an image with NamelessEnd that has what cannot be in one.
func checkNamelessEnd(image Image) error {
	if !image.NamelessEnd {
		return nil
	}
	if len(image.Pins) > 0 || len(image.Retired) > 0 {
		return fmt.Errorf("%w: it has pins or reclaimed objects", errNamelessEnd)
	}
	for _, o := range image.Objects {
		if o.Attr.Nlink == 0 {
			return fmt.Errorf("%w: it has an object without a name", errNamelessEnd)
		}
	}
	for _, e := range image.Entries {
		if e.Target == nil {
			return fmt.Errorf("%w: it has a removed name", errNamelessEnd)
		}
	}
	return nil
}
