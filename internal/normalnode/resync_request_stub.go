package normalnode

// Stands in for the core of task hb5, part 5, which is built elsewhere. Delete this file at the
// merge with it.

import (
	"context"
	"errors"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// ResyncRequested is what A ordered for Replica. Already: the same order was there before.
type ResyncRequested struct {
	Replica    record.UUID
	Checkpoint record.Hash
	Serial     uint64
	Policy     record.NormalRef
	Already    bool
}

// RequestResync orders replica to fetch A's newest checkpoint of volume.
func (c *CatchUp) RequestResync(context.Context, record.UUID, record.UUID) (ResyncRequested, error) {
	return ResyncRequested{}, errors.New("normalnode: the request of a replica resync is not built")
}
