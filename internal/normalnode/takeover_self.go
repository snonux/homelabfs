package normalnode

// A controller asks its own node without a session (T6 step 7, task ad5;
// docs/spec/Takeover/12-participant-messages.md, "The one door"). The transport opens no
// session of a node with itself, so this is the other way into the same participant.Door.
// The asker is this launch: etcd is asked for it as for any other. Nothing here starts a
// controller, sends a message, or turns the key on.

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
)

// ErrNoTakeover: this node has no takeover door. Without all_origin_takeover it answers no ask.
var ErrNoTakeover = errors.New("normalnode: this node has no takeover steps")

// AskSelf answers one request of this node's own launch, without a session. It has the same
// checks, limits and refusals as an ask on a takeover session: who may ask, the emergency, the
// place, the time of one ask, and the end of the door. The caller cannot name another launch as
// the asker. An error is no answer; what was stopped stays stopped.
func (n *Node) AskSelf(ctx context.Context, r participant.Request) (participant.Response, error) {
	if n.takeover == nil {
		return participant.Response{}, ErrNoTakeover
	}
	id := n.lifetime.Identity()
	if r.Cluster != (record.UUID{}) && r.Cluster != id.Cluster {
		return participant.Response{}, fmt.Errorf("%w: request of another cluster", participant.ErrInvalid)
	}
	return n.takeover.door.Ask(ctx, record.Launch{Node: id.Node, Incarnation: id.Incarnation}, r)
}
