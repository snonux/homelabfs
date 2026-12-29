package normalnode

// I6 of a move or an admission at A (task n15, conditions N1 and N7;
// docs/spec/Takeover/17-moving-a-replica.md, "What I6 stops"). The stop of new grants is one of
// its own beside the right of A (serving_gate.go), and belongs to the authority: Issued.Stop.
// No daemon calls Quiesce yet.

import (
	"context"
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/placement"
)

// Quiesce is placement.Local.Quiesce at A. It stops the new grants of every origin under the
// authority that q names, for good, and then says how far A granted and what it published. All
// else of A goes on. It is asked again until it answers: ErrNotReady says that a slot of A's own
// is still open.
//
// What it refuses it refuses before the stop, so A goes on granting: an authority other than the
// one installed, whose successor may serve here; one under which nothing was granted, since the
// records of a move have no cut for it; and an A with runs, for which a stop would be the end of
// its transaction service (N3).
//
// Who may ask, and which attempt is the current one, is looked at before, at the door of the node.
// It waits for the stream lock, so for a step that a disk holds up.
func (r *Replication) Quiesce(ctx context.Context, q placement.Quiesce) (placement.Quiesced, error) {
	_, hash, _, ok := r.installedAt()
	if !ok || r.roles == nil || hash != q.Predecessor {
		return placement.Quiesced{}, fmt.Errorf("%w: this node serves under another authority, or under none", placement.ErrNotReady)
	}
	cl, err := r.roles.closureFor(hash)
	switch {
	case err != nil:
		return placement.Quiesced{}, fmt.Errorf("%w: %w", placement.ErrNotReady, err)
	case cl.runs != nil:
		return placement.Quiesced{}, fmt.Errorf("normalnode: A has transactions, which a stop of new grants would end: %w", fsapi.Unsupported)
	case cl.issued == nil:
		return placement.Quiesced{}, fmt.Errorf("normalnode: A has no rights, so nobody counts its grants: %w", fsapi.Unsupported)
	}
	if n, err := cl.issued.Flush(ctx); err == nil && n == 0 {
		return placement.Quiesced{}, fmt.Errorf("%w: nothing was granted under this authority", placement.ErrNotReady)
	}
	cl.issued.Stop()
	return cl.quiesced(ctx)
}

// quiesced is A's answer once its grants are stopped. The stream lock lets a step that was
// granting end first. What waits without a grant is denied, unless a slot is open: then that
// happens in the step that ends the slot, or in the sweep.
func (c *closure) quiesced(ctx context.Context) (out placement.Quiesced, err error) {
	err = c.sequence(context.WithoutCancel(ctx), func(ctx context.Context) error {
		through, err := issuedFrontier{c.issued}.Flush(ctx)
		if err != nil {
			return err
		}
		if _, err := c.pump(ctx, record.UUID{}); err != nil {
			return err
		}
		out = placement.Quiesced{IssuedThrough: through}
		if cut := c.view.Frontiers().Visible; cut != nil && cut.Slot.Authority == c.hash {
			out.Boundary = []record.NormalCut{{Volume: c.serial.Stream().Volume, Selected: *cut}}
			if cut.Slot.Serial == through {
				return nil // every slot is published or resolved, whoever has heard of it
			}
		}
		h, open := c.machine.Holder()
		if !open || h.Launch.Node == c.serial.Stream().Origin {
			return fmt.Errorf("%w: slot %d of A's own is open", placement.ErrNotReady, through)
		}
		out.Head = &h.Launch.Node
		return nil
	})
	if err != nil {
		return placement.Quiesced{}, err
	}
	return out, nil
}
