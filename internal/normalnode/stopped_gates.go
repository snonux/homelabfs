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

// beforeInstall comes before every change of the authority, whoever makes it. It shuts the
// door to the takeover steps first and looks for a stopped gate then, so no ask is answered
// between the look and the install (C28). Then it makes the steps under a, which done puts behind the door
// if a was installed: else those of before are there again. A node that cannot say what it wrote has
// none (speaks). If they cannot be made nothing is installed.
//
// It waits for no step (C69). One that runs refuses the install, which then goes before the next
// asks (C39), but not if it has no chance anyway: it keeps nobody out for that.
func (n *Node) beforeInstall(ctx context.Context, a record.NormalAuthority) (done func(installed bool), err error) {
	done = func(bool) {}
	t := n.takeover
	var steps record.Hash // the authority that they are under, if there are any
	if t != nil {
		by, err := record.NormalAuthorityHash(a)
		if err != nil {
			return nil, err
		}
		shut, giveUp := t.door.Shut, t.door.GiveUp
		if ctx.Value(ownTry{}) != nil {
			shut, giveUp = t.door.ShutOwn, t.door.GiveUpOwn
		}
		if err := n.refuseStoppedGates(ctx, a); err != nil {
			giveUp(by)
			return nil, err
		}
		if err := t.fence.mayHaveRights(by); err != nil {
			giveUp(by)
			return nil, err
		}
		if n.promises.Closed(a) != nil {
			giveUp(by)
			by = record.Hash{}
		}
		reopen, err := shut(by)
		if err != nil {
			return nil, err
		}
		done = func(installed bool) {
			if installed {
				t.installed(steps)
			}
			reopen(installed)
		}
	}
	if err := n.refuseStoppedGates(ctx, a); err != nil {
		done(false)
		return nil, err
	}
	if t != nil && n.speaks() {
		if steps, err = n.bringSteps(a); err != nil {
			done(false)
			return nil, fmt.Errorf("normalnode: no takeover steps for the authority to install: %w", err)
		}
	}
	return done, nil
}

// bringSteps makes the steps that the install of a brings along, and tells what they are under: nothing, if
// a gives this node no right.
func (n *Node) bringSteps(a record.NormalAuthority) (record.Hash, error) {
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		return record.Hash{}, err
	}
	cfg, err := n.stepsUnder(a, hash)
	if err == nil {
		err = n.takeover.door.Next(cfg)
	}
	if err != nil || len(cfg.Closures) == 0 {
		return record.Hash{}, err
	}
	return hash, nil
}

// barred tells why this node answers no takeover step now (C31): an emergency was active at
// its start, the gate that decides about every normal frame is not in normal mode, or the registry on
// the disk says that one began since (C40).
func (n *Node) barred() error {
	switch {
	case n.emergencyActive:
		return ErrEmergencyActive
	case n.emergencyBarred != nil:
		if err := n.emergencyBarred(); err != nil {
			return err
		}
	}
	if n.takeover != nil && n.takeover.barred != nil {
		return n.takeover.barred()
	}
	return nil // without a registry this node knows of no emergency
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
