// Package rollback takes a volume back to a captured recovery set (task or3; docs/design/Rollback-in-the-daemon.md). Nothing in a
// daemon calls it yet.
package rollback

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/snapshot/restore"
	"git.buetow.org/homelabfs/internal/storage"
)

// Check validates a received set as a rollback, and makes the view that the volume begins with again. The caller gives in without the checkpoint, its
// predecessor and the required streams: those are read from the received journals. controls are the received control directories, which have the
// starts of an authority with transactions. It writes nothing.
func Check(ctx context.Context, in restore.Input, controls map[record.UUID]keepstore.Backend, limits logicalview.Limits) (*nextview.View, restore.Result, error) {
	none := restore.Result{}
	a := in.CheckpointInputs.Authority
	if in.Cut.Checkpoint == nil || len(a.Volumes) != 1 {
		return nil, none, fmt.Errorf("rollback: %w: a set without a checkpoint, or not of one volume", fsapi.Invalid)
	}
	if on, _ := a.Runs(); on {
		return checkStart(ctx, in, controls, limits)
	}
	from, err := published(ctx, in, *in.Cut.Checkpoint)
	if err != nil {
		return nil, none, err
	}
	at := from.Checkpoint()
	in.Checkpoint = at.Object
	if in.CheckpointInputs.Predecessor, err = from.Before(ctx); err != nil {
		return nil, none, fmt.Errorf("rollback: the checkpoint before that of the set: %w", err)
	}
	if in.CheckpointInputs.Required, err = streams(ctx, in, a); err != nil {
		return nil, none, err
	}
	result, err := restore.Validate(ctx, in)
	if err != nil {
		return nil, none, err
	}
	if err := whole(result); err != nil {
		return nil, none, err
	}
	raw, err := from.Get(ctx, at.Manifest.Baseline)
	if err != nil {
		return nil, none, fmt.Errorf("rollback: the files of the checkpoint: %w", err)
	}
	b, err := baseline.Decode(at.Manifest, raw)
	if err != nil {
		return nil, none, fmt.Errorf("rollback: the files of the checkpoint: %w", err)
	}
	v, err := nextview.Restored(ctx, a, b.ClaimsFrom(from.Get), limits)
	if err != nil {
		return nil, none, err
	}
	return atTheCut(v, result)
}

func whole(r restore.Result) error {
	if r.Route != restore.RouteRollback {
		return fmt.Errorf("rollback: %w: the set is a %s and not a rollback of the whole closure", fsapi.Unsupported, r.Route)
	}
	return nil
}

func atTheCut(v *nextview.View, r restore.Result) (*nextview.View, restore.Result, error) {
	_, cut := v.Through()
	if len(r.Cuts) != 1 || cut == nil || r.Cuts[0].Selected != *cut {
		return nil, restore.Result{}, fmt.Errorf("rollback: %w: the files end at another write than the record of the cut says", fsapi.Stale)
	}
	return v, r, nil
}

// startsIn is where a control directory has its starts (normalnode.TransactionsDirectory).
const startsIn = "transactions/starts"

// checkStart is Check for a set of an authority with transactions: the start that the record of the cut names, from any received control
// directory. At least A and B had it, as the barrier waited for that.
func checkStart(ctx context.Context, in restore.Input, controls map[record.UUID]keepstore.Backend, limits logicalview.Limits) (*nextview.View, restore.Result, error) {
	none := restore.Result{}
	l := limits.WithDefaults()
	var bad error
	for _, n := range ascending(slices.Collect(maps.Keys(controls))) {
		start, images, ok, err := keepstore.ReadStart(ctx, controls[n], startsIn, *in.Cut.Checkpoint, keepstore.StartLimits{Images: l.Storage})
		switch {
		case ctx.Err() != nil:
			return nil, none, ctx.Err()
		case err != nil:
			bad = errors.Join(bad, fmt.Errorf("node %s: %w", n, err))
			continue
		case !ok:
			continue
		case len(images) != 1:
			return nil, none, fmt.Errorf("rollback: %w: the start of the set is not of one volume", fsapi.Unsupported)
		}
		in.Mixed = &start.Checkpoint
		result, err := restore.Validate(ctx, in)
		if err == nil {
			err = whole(result)
		}
		if err != nil {
			return nil, none, err
		}
		v, err := nextview.RestoredStart(in.CheckpointInputs.Authority, start.Checkpoint, images[0])
		if err != nil {
			return nil, none, err
		}
		if err := logicalview.CheckBaseline(logicalview.Config{Authority: in.CheckpointInputs.Authority, NamelessEnd: v.Inherited().NamelessEnd, Limits: limits, Baseline: []storage.Snapshot{v.Inherited().Files}}); err != nil {
			return nil, none, fmt.Errorf("rollback: the files of the set have no room in a view with these limits: %w", err)
		}
		return atTheCut(v, result)
	}
	if bad != nil {
		return nil, none, fmt.Errorf("rollback: no received control directory has the start %x of the set whole: %w", *in.Cut.Checkpoint, bad)
	}
	return nil, none, fmt.Errorf("rollback: %w: no received control directory has the start %x of the set", fsapi.Stale, *in.Cut.Checkpoint)
}

// published finds the received journal whose current checkpoint is d. The captured one was current when the snapshots were taken, as nothing is
// published while a set is held.
func published(ctx context.Context, in restore.Input, d record.Hash) (*closurestore.Reader, error) {
	var first error
	for _, n := range nodesOf(in) {
		r, err := closurestore.OpenCurrent(ctx, in.Journals[n], in.Cluster, in.Closure)
		switch {
		case err == nil && r != nil && r.Checkpoint().Digest == d:
			return r, nil
		case err != nil && first == nil:
			first = fmt.Errorf("node %s: %w", n, err)
		}
	}
	if first != nil {
		return nil, fmt.Errorf("rollback: no received journal has the checkpoint %x of the set: %w", d, first)
	}
	return nil, fmt.Errorf("rollback: %w: no received journal has the checkpoint %x of the set as its current one", fsapi.Stale, d)
}

// streams are those of a that the received journals have, of whatever node. Older ones ended with the authority before, and what they
// decided is in the files that a began with.
func streams(ctx context.Context, in restore.Input, a record.NormalAuthority) ([]record.OriginStream, error) {
	v := a.Volumes[0]
	var all []record.OriginStream
	for _, n := range nodesOf(in) {
		for _, origin := range a.Admitted {
			found, err := segment.OriginStreams(ctx, in.Journals[n], a.Cluster, v.Volume, origin)
			if err != nil {
				return nil, fmt.Errorf("rollback: the journal of node %s: %w", n, err)
			}
			for _, s := range found {
				if s.Generation == v.Generation && s.Epoch == v.Epoch && !slices.Contains(all, s) {
					all = append(all, s)
				}
			}
		}
	}
	return all, nil
}

func nodesOf(in restore.Input) (all []record.UUID) {
	for n, b := range in.Journals {
		if b != nil {
			all = append(all, n)
		}
	}
	slices.SortFunc(all, func(a, b record.UUID) int { return slices.Compare(a[:], b[:]) })
	return all
}
