package daemoncli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// takeover-plan (task ad5, T3; docs/spec/Takeover/15-the-status-of-a-takeover.md, "The plan of a
// takeover"). The serving daemon makes the plan, since only it can read its open journals and knows
// its sessions; the command asks and prints. Neither changes anything.

const takeoverPlanHelp = `usage: homelabfs takeover-plan --config FILE [--volume UUID] [--lost-node UUID] [--authority HASH]

Asks the daemon of this node what a takeover would find now, and what blocks one. Give it on
each of the two nodes that are not A. Needs all_origin_takeover, and the daemon must run.
If one other node is lost, B or C, and A lives, give it on A and on the third one with that node as the lost one:
on A it is the plan of takeover-start --owner-stays, and the other one says LOST_NODE_NOT_A, which only means
that A is the place.
Without the three names the plan is BLOCKED (NOT_NAMED), but it shows them under found.

It only reads: it reserves nothing and stops nothing. With the keys of a whole takeover it asks
the other of the two nodes how much that has which this one lacks (NO_ROOM_FOR_SUCCESSOR).
The plan promises nothing about a later moment. What this node cannot know is under
not_known, and is never to be taken for fine.

Prints one JSON object. The exit code is 0 only if no block was found.
`

// errPlanBlocked makes the exit code of a plan that has a block.
var errPlanBlocked = errors.New("a takeover is blocked")

func runTakeoverPlan(ctx context.Context, args []string, output, stderr io.Writer) error {
	f := flag.NewFlagSet("takeover-plan", flag.ContinueOnError)
	f.SetOutput(stderr)
	f.Usage = func() {
		_, _ = io.WriteString(stderr, takeoverPlanHelp)
		f.PrintDefaults()
	}
	var ask admin.TakeoverPlanRequest
	config := f.String("config", "", "configuration of this node")
	f.StringVar(&ask.Volume, "volume", "", "the volume to take over")
	f.StringVar(&ask.LostNode, "lost-node", "", "the node that is lost, A of the old authority; at A the other node that is lost, B or C")
	f.StringVar(&ask.Authority, "authority", "", "the hash of the old authority, 64 hexadecimal digits")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *config == "" || f.NArg() != 0 {
		return fmt.Errorf("takeover-plan requires --config FILE and no positional arguments")
	}
	c, err := withSockets(loadStatusConfig(ctx, *config))
	if err != nil {
		return err
	}
	if !c.AllOrigin || !c.AllOriginTakeover {
		return fmt.Errorf("takeover-plan needs all_origin_takeover in the configuration")
	}
	if err := checkNode(c); err != nil {
		return err
	}
	plan, err := admin.CallTakeoverPlan(ctx, filepath.Join(c.ControlDir, serveAdminSocket), ask)
	if err != nil {
		return fmt.Errorf("there is no plan, and that says nothing about a takeover: %w", err)
	}
	return printTakeoverPlan(c, plan, output)
}

func printTakeoverPlan(c Config, plan admin.TakeoverPlan, output io.Writer) error {
	if plan.Found.Node != c.NodeID {
		return fmt.Errorf("the plan is of node %s, not of %s", plan.Found.Node, c.NodeID)
	}
	e := json.NewEncoder(output)
	e.SetIndent("", "  ")
	if err := e.Encode(plan); err != nil {
		return err
	}
	if plan.Verdict != admin.PlanNoBlock || len(plan.Blocks) > 0 {
		return fmt.Errorf("%w by %d reasons", errPlanBlocked, len(plan.Blocks))
	}
	return nil
}

// planOptionsOf is what the configuration alone says.
func planOptionsOf(c Config) normalnode.PlanOptions {
	return normalnode.PlanOptions{FrontEnd: frontEndStays(c), Whole: hasFenceKey(c)}
}

// takeoverPlanHook is Config.TakeoverPlan of the admin socket. The end of the daemon ends a plan,
// which would hold the end up otherwise. runs says whether the controller here goes on with an attempt; nil is no.
func takeoverPlanHook(daemon context.Context, c Config, node *normalnode.Node, runs func() bool) func(context.Context, admin.TakeoverPlanRequest) (admin.TakeoverPlan, error) {
	o := planOptionsOf(c)
	return func(ctx context.Context, ask admin.TakeoverPlanRequest) (admin.TakeoverPlan, error) {
		ctx, cancel := context.WithCancelCause(ctx)
		defer cancel(nil)
		stop := context.AfterFunc(daemon, func() { cancel(errors.New("the daemon ends")) })
		defer stop()
		o := o
		o.Attempt = runs != nil && runs()
		return node.TakeoverPlan(ctx, ask, o)
	}
}

// GetPolicy and Observe make reopeningGrants a normalnode.PlanReader. Only a plan asks.
func (g *reopeningGrants) GetPolicy(ctx context.Context) (coord.Snapshot, error) {
	return readReopening(ctx, g, func(c grantClient) (coord.Snapshot, error) {
		reader, ok := c.(normalnode.PlanReader)
		if !ok {
			return coord.Snapshot{}, coord.ErrDenied
		}
		return reader.GetPolicy(ctx)
	})
}

func (g *reopeningGrants) Observe(ctx context.Context, volume fsapi.UUID) (coord.Observation, error) {
	return readReopening(ctx, g, func(c grantClient) (coord.Observation, error) {
		reader, ok := c.(normalnode.PlanReader)
		if !ok {
			return coord.Observation{}, coord.ErrDenied
		}
		return reader.Observe(ctx, volume)
	})
}

var _ normalnode.PlanReader = (*reopeningGrants)(nil)
