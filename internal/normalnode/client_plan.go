package normalnode

import (
	"context"
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// clientWrites plans a WRITE that names its object and no handle: handles are
// A's own, and an origin has none. It opens the object for writing with the
// caller's credentials, plans the WRITE through that handle and releases it,
// all inside the one observation of the plan, as A's read server does for READ
// (sequencer/reads.go). So the file's mode is checked for every WRITE.
//
// It plans nothing while A's disk is below the write floor. That is before the grant, so the
// request is denied and leaves no slot open. With the permanent ledger a known operation hears first that it is known;
// without it the floor comes first, which no origin sees: none sends a request twice.
type clientWrites struct {
	*fsservice.LogicalPlanner
	room *diskRoom
}

var _ sequencer.ExactPlanner = clientWrites{}

func (p clientWrites) Plan(ctx context.Context, o *logicalview.Observation, cred fsapi.Cred, c fsapi.Command, claim fsapi.UUID, allocation fsapi.ObjectID) (fsservice.Planned, error) {
	return p.PlanExact(ctx, o, cred, c, claim, allocation, nil)
}

func (p clientWrites) PlanExact(ctx context.Context, o *logicalview.Observation, cred fsapi.Cred, c fsapi.Command, claim fsapi.UUID, allocation fsapi.ObjectID, same func(record.Intent) error) (planned fsservice.Planned, err error) {
	if err := p.AskLedger(claim); err != nil {
		return fsservice.Planned{}, err // before the file's own errors
	}
	if err := p.room.begin(ctx, 1); err != nil {
		return fsservice.Planned{}, err
	}
	if c.Operation != fsapi.Write || c.Handle != 0 {
		return p.LogicalPlanner.PlanExact(ctx, o, cred, c, claim, allocation, same)
	}
	opened, err := p.Observe(ctx, o, cred, fsapi.Command{Operation: fsapi.Open, Mount: c.Mount, Object: c.Object, Flags: fsapi.OpenFlags{Access: fsapi.WriteOnly}})
	if err != nil {
		return fsservice.Planned{}, err
	}
	defer func() {
		_, released := p.Observe(ctx, o, cred, fsapi.Command{Operation: fsapi.Release, Mount: c.Mount, Generation: opened.Generation, Handle: opened.Handle})
		if err == nil && released != nil {
			err = fmt.Errorf("normalnode: release the write's handle: %w", released)
		}
	}()
	c.Generation, c.Handle = opened.Generation, opened.Handle
	return p.LogicalPlanner.PlanExact(ctx, o, cred, c, claim, allocation, same)
}
