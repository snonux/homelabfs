package daemoncli

// takeover-floors (task ad5, T12; docs/spec/Takeover/19-the-successor.md, "The keys of a whole takeover"): the first floor of each
// guest at this node. Both other nodes have to answer for it, unless a person says that one of them is gone for good, and no takeover can stop a
// guest without a floor. Hence the plan names what is missing while all three still run.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

const takeoverFloorsHelp = `usage: homelabfs takeover-floors --config FILE --volume UUID [--new-guests] [--node-gone NODE]

For a node with ` + fenceDirField + `: writes the first floor of each guest of the allowlist that
has none at this node, from what both other nodes have. A floor is the last thing that this node
accepted from the fence broker about a guest. Give it on each of the three nodes while all three run,
once they serve: without it a takeover is refused.
takeover-plan is blocked by ` + blockNoFloor + ` until then. A floor that is there is never changed.

--new-guests  you know that no broker ever stopped a guest that no node has a floor of. It is right for
              a new cluster. After the control_dir of a node was lost, give the command without it.
--node-gone   you know that the disk of this one other node is gone for good. Then the floor of the third
              node is enough. It is refused if NODE answers. Whether the store of the fence broker was put
              back to an older state is noticed from that floor on, not before. If the third node has no
              floor either, --new-guests has to be true as well: look into the store with hfs-fence broker-show.
` + olderBuildHelp

// blockNoFloor is a block of the plan, beside those of normalnode.
const blockNoFloor = "NO_FLOOR"

func runTakeoverFloors(ctx context.Context, args []string, output, stderr io.Writer) error {
	f, config := takeoverFlags(admin.OpTakeoverFloors, takeoverFloorsHelp, stderr)
	r := admin.TakeoverRequest{Operation: admin.OpTakeoverFloors}
	f.StringVar(&r.Volume, "volume", "", "the volume of the node")
	f.BoolVar(&r.NewGuests, "new-guests", false, "a guest without a floor at any node was never stopped by a broker")
	gone := f.String("node-gone", "", "the disk of this other node is gone for good")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *gone != "" {
		r.NodeGone = []string{*gone}
	}
	if *config == "" || r.Volume == "" || f.NArg() != 0 {
		return errors.New("takeover-floors requires --config FILE and --volume, and no positional arguments")
	}
	return giveTakeoverCommand(ctx, *config, r, "", output, stderr)
}

// settleFloors carries the command out. What it wrote before an error stays, and is right: each guest is for itself.
func (t *takeoverControl) settleFloors(ctx context.Context, r admin.TakeoverRequest) (reply admin.TakeoverReply, err error) {
	if t.fence == nil {
		return reply, refusedFor(takeoverNotBuilt, "nothing: without the keys nobody asks for a floor", "this daemon runs without "+fenceDirField+" and "+guestField)
	}
	words := normalnode.FloorWords{New: r.NewGuests}
	for _, node := range r.NodeGone { // one at most (admin)
		if words.Gone, err = fsapi.ParseUUID(node); err != nil {
			return reply, fmt.Errorf("the node that is gone: %w", err)
		}
	}
	if err := t.fence.settle(ctx, words); err != nil {
		return reply, err
	}
	t.log.Info("takeover: each guest of the allowlist has a floor at this node", "new_guests", r.NewGuests, "node_gone", r.NodeGone)
	reply.Note = "each guest of the allowlist has a floor at this node"
	return reply, nil
}

// useNode gives the fence what it asks of the node, which starts after it.
func (f *takeoverFence) useNode(node *normalnode.Node, r normalnode.TakeoverRoute) {
	if f == nil {
		return
	}
	f.base, f.newDisk = node.SaveBase, node.NewDiskFiles
	f.settle = node.TakeoverSettleFloors(r)
	f.lacks = func(ctx context.Context) (out []string, err error) {
		allow, err := codec.DecodeAllowlist(f.node.Allowlist)
		if err != nil {
			return nil, err
		}
		own, err := node.TakeoverFloors(r)(node.Identity().Node)
		if err != nil {
			return nil, err
		}
		for _, g := range allow.Targets {
			if _, err := own.Floor(ctx, g.VM); err != nil {
				out = append(out, g.Name+": "+err.Error())
			}
		}
		return out, nil
	}
}

type planFunc = func(context.Context, admin.TakeoverPlanRequest) (admin.TakeoverPlan, error)

// withFloors puts what lacks into each plan of this node.
func (t *takeoverControl) withFloors(plan planFunc) planFunc {
	if t == nil || t.fence == nil {
		return plan
	}
	return func(ctx context.Context, ask admin.TakeoverPlanRequest) (admin.TakeoverPlan, error) {
		p, err := plan(ctx, ask)
		if err != nil {
			return p, err
		}
		lacks, err := t.fence.lacks(ctx)
		if err != nil {
			return p, err
		}
		if len(lacks) > 0 {
			p.Verdict = admin.PlanBlocked
			p.Blocks = append(p.Blocks, admin.PlanLine{Name: blockNoFloor, Reason: "no floor at this node of " + strings.Join(lacks, "; "),
				Needs: "a person: takeover-floors at this node while all three nodes run, or with --node-gone if one of them is gone for good. " + takeover.RestartCost})
		}
		return p, nil
	}
}
