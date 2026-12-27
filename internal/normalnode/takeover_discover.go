package normalnode

// D1 at this node (task ad5, T3; docs/spec/Takeover/06-rc02-steps-and-partner-trigger.md). It
// reads what a takeover plan reads. No daemon calls it yet: the controller of an attempt will (T9).

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// ErrNotDiscovery: the step is not D1. D2 to D5 change something, and are built by T9.
var ErrNotDiscovery = errors.New("normalnode: only the closure discovery D1 is built")

// closureDiscoverer is a transition.Discoverer for D1. look reads the facts of now.
type closureDiscoverer struct {
	look func(context.Context) (planFacts, error)
}

var _ transition.Discoverer = closureDiscoverer{}

// Discoverer is D1 at this node.
func (n *Node) Discoverer() (transition.Discoverer, error) {
	if n.takeover == nil {
		return nil, ErrNoPlan
	}
	return closureDiscoverer{look: func(ctx context.Context) (planFacts, error) {
		authority, hash, _, ok := n.repl.installedAt()
		if !ok {
			return planFacts{}, errors.New("normalnode: D1 needs an installed authority")
		}
		f := planFacts{self: n.repl.local, known: true, installed: true, authority: authority, hash: hash}
		f.sessions, f.peers = n.repl.planSessions()
		f.disk = n.planDiskInTime(ctx, f.authority, f.hash)
		return f, context.Cause(ctx)
	}}, nil
}

func (closureDiscoverer) Participants(context.Context, transition.Request) ([]record.UUID, error) {
	return nil, nil // D1 is a central step
}

// Perform answers D1. It holds rather than guesses: an unread frame is WAITING(discovery).
func (c closureDiscoverer) Perform(ctx context.Context, r transition.Request) (transition.Outcome, error) {
	if r.Step.ID != "D1" {
		return transition.Outcome{}, fmt.Errorf("%w, not %q", ErrNotDiscovery, r.Step.ID)
	}
	f, err := c.look(ctx)
	if err != nil {
		return transition.Outcome{}, err
	}
	if len(r.Header.Predecessors) != 1 || r.Header.Predecessors[0] != f.hash {
		return transition.Outcome{}, fmt.Errorf("normalnode: the attempt is not about authority %x, which is installed", f.hash[:8])
	}
	out := transition.Discover(f.disk.discovery(f.authority))
	if out.Hold != transition.Running {
		return out, nil
	}
	if f.disk.selected == 0 && f.disk.base() == 0 {
		return transition.Outcome{Hold: transition.NeedsOperator, Reason: "no-selected-slot"}, nil
	}
	if _, err := f.pair(); err != nil {
		return transition.Outcome{Hold: transition.Waiting, Reason: "partner-unavailable"}, nil
	}
	out.Evidence = []transition.Evidence{{Class: transition.ClassAuthority, Digest: f.hash}}
	return out, nil
}

// Verify looks again, and is false for anything but the same answer.
func (c closureDiscoverer) Verify(ctx context.Context, r transition.Request, evidence []transition.Evidence) (bool, error) {
	out, err := c.Perform(ctx, r)
	if err != nil {
		return false, err
	}
	same := func(a, b transition.Evidence) bool {
		return a.Class == b.Class && a.Digest == b.Digest && slices.Equal(a.Locator, b.Locator)
	}
	return len(out.Evidence) > 0 && slices.EqualFunc(out.Evidence, evidence, same), nil
}
