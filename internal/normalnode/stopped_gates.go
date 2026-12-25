package normalnode

// No install over a stopped gate (T6 slice 6a, task ad5;
// docs/spec/Takeover/12-participant-messages.md, "A stored answer holds the node"). A node
// that answered a takeover step stopped its rights under that authority for good. Before C1
// no promise says so, only the stored answer, so every install asks for one: also without
// ReplicationConfig.Takeover, because taking the key away must not open the gates.

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/vfs"
)

// ErrStoppedGates refuses an authority under which this node answered a takeover step
// (participant.ErrGatesStopped), or any if an answer cannot be read.
var ErrStoppedGates = errors.New("normalnode: this authority is not installed after an answer to a takeover")

// answeredGates looks at the answers on the disk of a node without the answer store. Nobody
// writes any while this process runs, so a look that read everything is the last one.
type answeredGates struct {
	controlDir string

	mu    sync.Mutex
	known bool
	gates participant.Gates
}

func (g *answeredGates) held(ctx context.Context, cluster, node record.UUID, authority record.Hash) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.known {
		root, err := vfs.NewOS(ctx, g.controlDir)
		if err != nil {
			return err
		}
		defer func() { _ = root.Close() }()
		gates, err := participant.Look(ctx, root, cluster, node)
		if err != nil {
			return err
		}
		g.gates, g.known = gates, gates.Known()
	}
	return g.gates.Held(authority)
}

// refuseStoppedGates is nil only if no stored answer of this node can be about a.
func (n *Node) refuseStoppedGates(ctx context.Context, a record.NormalAuthority) error {
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		return err
	}
	if n.takeover != nil {
		err = n.takeover.answers.Held(hash)
	} else {
		id := n.lifetime.Identity()
		err = n.answered.held(ctx, id.Cluster, id.Node, hash)
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrStoppedGates, err)
	}
	return nil
}
