package normalnode

import (
	"context"
	"errors"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// errNoReplicaView is the answer of the stub.
var errNoReplicaView = errors.New("normalnode: this build cannot rebuild a replica's view")

// replicaView rebuilds the volume's view at exactly slot from this node's own disk. It is a
// stub until the rebuild is built (hb5).
func (c *CatchUp) replicaView(context.Context, uint64) (*logicalview.Store, record.SelectedRef, error) {
	return nil, record.SelectedRef{}, errNoReplicaView
}
