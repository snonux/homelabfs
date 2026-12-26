package normalnode

import (
	"context"
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Only a gated catch-up producer can opt in. Keep its observer and
// require the independent exact comparison at the sequencer.
func (c ReplicationConfig) checkSnapshotPlanner() error {
	if c.PlanSnapshotRequests && (!c.SnapshotGate || c.Client != nil || c.Promises == nil ||
		c.Checkpoints == nil || !c.Checkpoints.FromCatchUp || c.OrderedReplica || c.Takeover != nil ||
		c.Roles == nil || c.Roles.runs != nil || !c.Roles.ExactRequests || c.Carrier == nil || c.Carrier.Planner != nil) {
		return fmt.Errorf("normalnode: installed planner requires gated catch-up, promises and exact requests without another planner, clients, runs or takeover")
	}
	return nil
}

// Admit and snapshot the single-volume scope together. Decode outside
// the lock. Request then admits the same header again before enqueue.
func (r *Replication) planSnapshotRequest(ctx context.Context, c record.NormalControl) (Planning, error) {
	q, ok := c.Payload.(record.Request)
	if !ok {
		return Planning{}, fsapi.Invalid
	}
	permission, err := r.snapshotRequestView(c.Header, q.Origin)
	if err != nil {
		return Planning{}, err
	}
	return InternalPlanner(q.Origin.Volume, permission)(ctx, c)
}

func (r *Replication) snapshotRequestView(h record.ControlHeader, stream record.OriginStream) (fsapi.UUID, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.admitLocked(h); err != nil {
		return fsapi.UUID{}, err
	}
	a := r.authority
	if r.roles == nil || !r.roles.cfg.ExactRequests || r.local != a.Sequencer || len(a.Volumes) != 1 {
		return fsapi.UUID{}, ErrNotReady
	}
	if !stream.Journal.Valid() || stream != originStream(*a, h.Sender.Node, stream.Journal) {
		return fsapi.UUID{}, fsapi.Invalid
	}
	return r.roles.cfg.PermissionView, nil
}
